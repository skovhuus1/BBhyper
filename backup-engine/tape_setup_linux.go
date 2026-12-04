package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

func RegisterTapeRepository(ctx context.Context, request TapeRepositoryRegistration) error {
	if !request.Valid() {
		return ErrTapeMedia
	}
	drives, err := discoverTapeDrives()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(drives, func(drive TapeDrive) bool { return drive.ID == request.DriveID }) {
		return ErrTapeDriveUnavailable
	}
	if request.Changer != nil {
		if _, err := tapeChangerPath(request.Changer.ID); err != nil {
			return err
		}
	}
	return registerTapeRepository(ctx, ManagedRepositoriesDir, tapeStateDir, request)
}

func registerTapeRepository(ctx context.Context, config, state string, request TapeRepositoryRegistration) error {
	if !request.Valid() {
		return ErrTapeMedia
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(request.RecoveryIdentity))
	if err != nil {
		return ErrManagedRepository
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return err
	}
	defer registry.Close()
	if err := tryBackupLock(registry.dir, unix.LOCK_EX); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	id := request.RepositoryID
	if err := checkRepositoryIDAvailable(registry.root, id, tapeProfileSuffix); err != nil {
		return err
	}
	profile := tapeRepositoryProfile{ID: id, Name: request.Name, DriveID: request.DriveID, Changer: request.Changer,
		IdentityFile: filepath.Join(config, "."+id+".tape-age")}
	previous, err := loadTapeProfile(registry.root, id)
	if err == nil && !sameTapeProfile(previous, profile) || err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrManagedRepository
	}
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	if err := saveSetupSecret(registry, profile.IdentityFile, secret); err != nil {
		return err
	}
	if err := initializeTapeCatalog(state, id); err != nil {
		return err
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return publishMatchingMetadata(registry, id+tapeProfileSuffix, raw)
}

func OpenTapeCatalogPage(set string, offset, limit int) (TapeCatalogPage, error) {
	if offset < 0 || offset > tapePointLimit || limit < 1 || limit > 100 {
		return TapeCatalogPage{}, ErrTapeMedia
	}
	profile, err := registeredTapeProfile(ManagedRepositoriesDir, set)
	if err != nil {
		return TapeCatalogPage{}, err
	}
	repository := &tapeRepository{profile: profile, state: tapeStateDir}
	catalog, err := repository.catalog()
	if err != nil {
		return TapeCatalogPage{}, err
	}
	page := TapeCatalogPage{DriveID: profile.DriveID, Changer: profile.Changer, ActiveVolume: catalog.ActiveVolume,
		Volumes: make([]TapeCatalogVolume, 0, len(catalog.Volumes)), Points: make([]TapeCatalogPoint, 0, limit)}
	for _, current := range catalog.Volumes {
		next, used := catalog.volumeUsage(current.ID)
		page.Volumes = append(page.Volumes, TapeCatalogVolume{TapeVolume: current.TapeVolume, Closed: current.Closed,
			UsedBytes: used, PointCount: next - 1})
	}
	for index := offset; index < len(catalog.Points) && len(page.Points) < limit; index++ {
		point := catalog.Points[len(catalog.Points)-index-1]
		label := catalog.Volumes[catalog.volume(point.VolumeID)].Label
		page.Points = append(page.Points, TapeCatalogPoint{ID: point.PointID, Volume: label,
			ManifestSHA256: point.ManifestSHA256, Bytes: point.Bytes, CreatedAt: point.CreatedAt})
	}
	if next := offset + len(page.Points); next < len(catalog.Points) {
		page.NextOffset = &next
	}
	return page, nil
}

func registeredTapeProfile(config, set string) (tapeRepositoryProfile, error) {
	registry, err := openDirectory(config)
	if err != nil {
		return tapeRepositoryProfile{}, err
	}
	defer registry.Close()
	return loadTapeProfile(registry.root, set)
}

func RunTapeVolumeCommand(ctx context.Context, command TapeVolumeCommand) (TapeVolumeResult, error) {
	if !command.Valid() {
		return TapeVolumeResult{}, ErrTapeMedia
	}
	profile, err := registeredTapeProfile(ManagedRepositoriesDir, command.RepositoryID)
	if err != nil {
		return TapeVolumeResult{}, err
	}
	repository, err := connectTapeRepository(ctx, profile)
	if err != nil {
		return TapeVolumeResult{}, err
	}
	defer repository.close()
	return repository.operate(command)
}

func (r *tapeRepository) operate(command TapeVolumeCommand) (TapeVolumeResult, error) {
	if !command.Valid() || command.RepositoryID != r.profile.ID {
		return TapeVolumeResult{}, ErrTapeMedia
	}
	directory, err := openTapeCatalog(r.state, r.profile.ID)
	if err != nil {
		return TapeVolumeResult{}, err
	}
	defer directory.Close()
	catalog, err := directory.tapeCatalogLock(r.profile.ID)
	if err != nil {
		return TapeVolumeResult{}, err
	}
	if command.Action == "load" {
		return r.loadCartridge(catalog, command.VolumeID)
	}
	drive, err := r.open(r.ctx, r.profile.DriveID, command.Action == "label")
	if err != nil {
		return TapeVolumeResult{}, err
	}
	defer drive.Close()
	var volume TapeVolume
	switch command.Action {
	case "label":
		volume, err = nextTapeLabel(catalog, command.VolumeID, command.Label, command.Capacity)
		if err != nil {
			return TapeVolumeResult{}, err
		}
		if r.profile.Changer != nil {
			if err := r.matchChangerLabel(volume.Label); err != nil {
				return TapeVolumeResult{}, err
			}
		}
		volume, err = labelTapeVolume(r.ctx, drive, volume)
		if err != nil {
			return TapeVolumeResult{}, err
		}
		if err := catalog.addVolume(volume, true); err != nil {
			return TapeVolumeResult{}, err
		}
	case "eject", "import":
		volume, err = loadedTapeVolume(r.ctx, drive)
		if err != nil {
			return TapeVolumeResult{}, err
		}
		if volume.SetID != catalog.SetID {
			return TapeVolumeResult{}, ErrTapeVolumeNeeded
		}
		if command.Action == "eject" {
			next, _ := catalog.volumeUsage(volume.ID)
			if r.profile.Changer != nil {
				return TapeVolumeResult{Volume: volume, PointCount: next - 1}, r.unloadCartridge(volume)
			}
			return TapeVolumeResult{Volume: volume, PointCount: next - 1}, drive.eject(r.ctx)
		}
		if err := catalog.addVolume(volume, false); err != nil {
			return TapeVolumeResult{}, err
		}
	}
	if _, err := reconcileTapeVolume(r.ctx, drive, &catalog, volume, r.keys.identities...); err != nil {
		return TapeVolumeResult{}, err
	}
	if err := saveTapeCatalog(directory, catalog); err != nil {
		return TapeVolumeResult{}, err
	}
	next, _ := catalog.volumeUsage(volume.ID)
	return TapeVolumeResult{Volume: volume, PointCount: next - 1}, nil
}
