package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const tapeProfileSuffix = ".tape.json"

type tapeRepositoryProfile struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	DriveID      string              `json:"driveId"`
	IdentityFile string              `json:"identityFile"`
	Changer      *TapeChangerBinding `json:"changer,omitempty"`
}

func loadTapeProfile(root *os.Root, id string) (tapeRepositoryProfile, error) {
	var profile tapeRepositoryProfile
	if !ValidID(id) {
		return profile, ErrTapeMedia
	}
	raw, err := readMetadata(root, id+tapeProfileSuffix, 8192)
	if err != nil {
		return profile, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || profile.ID != id ||
		!validRepositoryName(profile.Name) || !digestPattern.MatchString(profile.DriveID) || !validConfigPath(profile.IdentityFile) ||
		(profile.Changer != nil && !profile.Changer.valid()) {
		return tapeRepositoryProfile{}, ErrTapeMedia
	}
	return profile, nil
}

func sameTapeProfile(left, right tapeRepositoryProfile) bool {
	if left.ID != right.ID || left.Name != right.Name || left.DriveID != right.DriveID || left.IdentityFile != right.IdentityFile {
		return false
	}
	if left.Changer == nil || right.Changer == nil {
		return left.Changer == nil && right.Changer == nil
	}
	return *left.Changer == *right.Changer
}

type tapeRepository struct {
	ctx       context.Context
	profile   tapeRepositoryProfile
	state     string
	keys      offsiteKeys
	open      func(context.Context, string, bool) (sequentialTape, error)
	stage     *os.File
	stageName string
}

func connectTapeRepository(ctx context.Context, profile tapeRepositoryProfile) (*tapeRepository, error) {
	keys, err := readOffsiteKeys(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	return &tapeRepository{ctx: ctx, profile: profile, state: tapeStateDir, keys: keys, open: openTapeDrive}, nil
}

func (r *tapeRepository) recipients() []age.Recipient { return r.keys.recipients() }
func (r *tapeRepository) close()                      {}

func (r *tapeRepository) checkMarker(create bool) error {
	if create {
		return ErrTapeMedia
	}
	_, err := r.catalog()
	return err
}

func (r *tapeRepository) catalog() (tapeCatalogState, error) {
	directory, err := openTapeCatalog(r.state, r.profile.ID)
	if err != nil {
		return tapeCatalogState{}, err
	}
	defer directory.Close()
	return readTapeCatalog(directory, r.profile.ID)
}

func (r *tapeRepository) checkDestination() error {
	catalog, err := r.catalog()
	if err != nil {
		return err
	}
	if catalog.ActiveVolume == "" {
		return ErrTapeVolumeNeeded
	}
	index := catalog.volume(catalog.ActiveVolume)
	if index < 0 {
		return ErrTapeCatalogChanged
	}
	drive, err := r.open(r.ctx, r.profile.DriveID, true)
	if err != nil {
		return err
	}
	defer drive.Close()
	return r.matchVolume(drive, catalog.Volumes[index].TapeVolume)
}

func (r *tapeRepository) matchVolume(drive sequentialTape, expected TapeVolume) error {
	volume, err := loadedTapeVolume(r.ctx, drive)
	if errors.Is(err, io.EOF) || errors.Is(err, unixTapeBlank) || errors.Is(err, ErrTapeMedia) {
		return ErrTapeVolumeNeeded
	}
	if err != nil {
		return err
	}
	if !sameTapeVolume(volume, expected) {
		return ErrTapeVolumeNeeded
	}
	return nil
}

func (r *tapeRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	if r.stage != nil && name == r.stageName {
		info, err := r.stage.Stat()
		if err != nil {
			return Manifest{}, err
		}
		return readOffsiteArchive(r.ctx, io.NewSectionReader(r.stage, 0, info.Size()), input.PointID, input.ManifestSHA256, stage, r.keys.identities...)
	}
	if name != offsiteObjectName(input.PointID) {
		return Manifest{}, ErrTapeMedia
	}
	catalog, err := r.catalog()
	if err != nil {
		return Manifest{}, err
	}
	index := catalog.point(input.PointID)
	if index < 0 {
		return Manifest{}, os.ErrNotExist
	}
	point := catalog.Points[index]
	if point.ManifestSHA256 != input.ManifestSHA256 {
		return Manifest{}, ErrIntegrity
	}
	volume := catalog.Volumes[catalog.volume(point.VolumeID)].TapeVolume
	drive, err := r.open(r.ctx, r.profile.DriveID, false)
	if err != nil {
		return Manifest{}, err
	}
	defer drive.Close()
	if err := r.matchVolume(drive, volume); err != nil {
		return Manifest{}, err
	}
	return verifiedTapePoint(r.ctx, drive, volume, point, stage, r.keys.identities...)
}

func (r *tapeRepository) publish(name, manifest string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error {
	pointID, ok := strings.CutSuffix(name, ".bbh.age")
	if !ok || !ValidID(pointID) || !digestPattern.MatchString(manifest) {
		return ErrTapeMedia
	}
	stage, err := os.CreateTemp(r.state, ".bbhyper-tape-archive-")
	if err != nil {
		return err
	}
	defer stage.Close()
	if err := os.Remove(stage.Name()); err != nil {
		return err
	}
	digest := sha256.New()
	if err := write(&boundedArchiveWriter{ctx: r.ctx, file: io.MultiWriter(stage, digest), remaining: maximumBytes, overflow: ErrTapeMedia}); err != nil {
		return err
	}
	size, err := stage.Seek(0, io.SeekCurrent)
	if err != nil || size <= 0 {
		return errors.Join(ErrTapeMedia, err)
	}
	r.stage, r.stageName = stage, ".bbhyper-tape-stage"
	defer func() { r.stage, r.stageName = nil, "" }()
	if err := verify(r.stageName); err != nil {
		return err
	}
	point := tapePointRecord{SetID: r.profile.ID, PointID: pointID, ManifestSHA256: manifest, Bytes: uint64(size),
		ArchiveSHA256: hex.EncodeToString(digest.Sum(nil)), CreatedAt: time.Now().UTC()}
	return r.append(point, io.NewSectionReader(stage, 0, size))
}

func (r *tapeRepository) append(point tapePointRecord, archive io.Reader) error {
	directory, err := openTapeCatalog(r.state, r.profile.ID)
	if err != nil {
		return err
	}
	defer directory.Close()
	catalog, err := directory.tapeCatalogLock(r.profile.ID)
	if err != nil {
		return err
	}
	if catalog.point(point.PointID) >= 0 {
		return os.ErrExist
	}
	index := catalog.volume(catalog.ActiveVolume)
	if index < 0 {
		return ErrTapeVolumeNeeded
	}
	volume := catalog.Volumes[index].TapeVolume
	drive, err := r.open(r.ctx, r.profile.DriveID, true)
	if err != nil {
		return err
	}
	defer drive.Close()
	if err := r.matchVolume(drive, volume); err != nil {
		return err
	}
	adopted, err := reconcileTapeVolume(r.ctx, drive, &catalog, volume, r.keys.identities...)
	if err != nil {
		return err
	}
	if adopted {
		if err := saveTapeCatalog(directory, catalog); err != nil {
			return err
		}
		if catalog.point(point.PointID) >= 0 {
			return os.ErrExist
		}
	}
	point.VolumeID = volume.ID
	next, used := catalog.volumeUsage(volume.ID)
	point.File = next
	if len(catalog.Points) >= tapePointLimit || !point.valid() ||
		(volume.Capacity != 0 && point.occupiedBytes() > volume.Capacity-min(volume.Capacity, used)) {
		return ErrTapeSetFull
	}
	end, err := drive.appendPosition(r.ctx)
	if err != nil || end != next {
		return errors.Join(ErrTapeCatalogChanged, err)
	}
	if err := writeTapePoint(r.ctx, drive, point, archive); err != nil {
		if errors.Is(err, unix.ENOSPC) {
			err = errors.Join(ErrTapeSetFull, err)
		}
		return err
	}
	if err := drive.filemark(r.ctx); err != nil {
		return err
	}
	if _, err := verifiedTapePoint(r.ctx, drive, volume, point, nil, r.keys.identities...); err != nil {
		return err
	}
	if err := catalog.addPoint(point); err != nil {
		return err
	}
	return saveTapeCatalog(directory, catalog)
}
