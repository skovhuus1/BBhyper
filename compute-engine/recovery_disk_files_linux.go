package compute

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/backup-engine"
)

func ListRecoveryDiskFilesystems(ctx context.Context, source RecoveryDiskAnalysisRequest) ([]BackupFilesystem, error) {
	return recoveryDiskGuestReader(ctx, source, DefinitionsDir, "/var/lib", "/run").filesystems()
}

func ListRecoveryDiskDirectory(ctx context.Context, source RecoveryDiskAnalysisRequest, device, directory string) ([]BackupDirectoryEntry, error) {
	return recoveryDiskGuestReader(ctx, source, DefinitionsDir, "/var/lib", "/run").directory(device, directory)
}

func RecoverDiskFile(ctx context.Context, source RecoveryDiskAnalysisRequest, device, guestPath, target string) (RecoveredFile, error) {
	return recoveryDiskGuestReader(ctx, source, DefinitionsDir, "/var/lib", "/run").recoverFile(ctx, device, guestPath, target)
}

func recoveryDiskGuestReader(ctx context.Context, source RecoveryDiskAnalysisRequest, definitions, state, runtime string) guestRecoveryReader {
	return func(operations []string, consume func(io.Reader) error) error {
		if !source.Valid() {
			return ErrRecoveryAnalysisUnavailable
		}
		if _, err := os.Stat(guestfish); err != nil {
			return err
		}
		operation, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		file, before, err := openRecoveryAnalysisSource(operation, source, definitions, state, runtime)
		if err != nil {
			return err
		}
		defer file.Close()

		// Only the isolated QEMU process reads the QCOW2 format. The appliance
		// mounts guest filesystems over the read-only export of virtual bytes.
		if recoveryQCOW2Header(file, before.Size).Header != "standalone" {
			return ErrRecoveryDiskFileFormat
		}
		view, err := openReadOnlyDiskView(operation, openDiskImport{file: file, info: before}, "qcow2", "")
		if err != nil {
			return err
		}
		err = runGuestRecovery(operation, view.work, operations, consume)
		view.Close()
		if err != nil {
			return err
		}
		// Validate the observed revision and ensure the disk is still orphaned
		// before the filesystem listing or recovered file is published.
		current, _, err := openRecoveryAnalysisSource(operation, source, definitions, state, runtime)
		if err != nil {
			return err
		}
		return current.Close()
	}
}

func BrowseRecoveryDisk(ctx context.Context, query RecoveryDiskFileQuery) (RecoveryDiskFilePage, error) {
	return browseRecoveryDisk(query, recoveryQueryReader(ctx, query))
}

func recoveryQueryReader(ctx context.Context, query RecoveryDiskFileQuery) guestRecoveryReader {
	if query.Backup == nil {
		return recoveryDiskGuestReader(ctx, query.Source, DefinitionsDir, "/var/lib", "/run")
	}
	source := *query.Backup
	return func(operations []string, consume func(io.Reader) error) error {
		return withBackupFilePoint(source, query.OffsiteStageID, func(point *backup.Point) error {
			return readGuestBackup(ctx, point, query.BackupDiskID, operations, consume)
		})
	}
}

func withBackupFilePoint(source backup.VerificationRequest, stageID string, use func(*backup.Point) error) error {
	var repository *backup.Repository
	var err error
	if source.Offsite {
		lock, openErr := openPreparedBackupFiles(stageID, source)
		if openErr != nil {
			return openErr
		}
		defer lock.Close()
		repository, err = backup.OpenRepository(filepath.Join(lock.Name(), "repository"))
	} else {
		repository, err = backup.OpenRegisteredRepository(source.RepositoryID)
	}
	if err != nil {
		return errors.Join(backup.ErrManagedRepository, err)
	}
	defer repository.Close()
	point, err := repository.OpenPoint(source.PointID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !errors.Is(err, backup.ErrIntegrity) {
			return ErrRecoveryBackupPointMissing
		}
		return err
	}
	defer point.Close()
	if point.SHA256 != source.ManifestSHA256 {
		return backup.ErrIntegrity
	}
	return use(point)
}

func RecoveryDiskFileBrowserReady() bool {
	_, guestfishErr := os.Stat(guestfish)
	_, converterErr := os.Stat(diskConverter)
	_, nbdErr := os.Stat(guestFilesystemNBD)
	return guestfishErr == nil && converterErr == nil && nbdErr == nil
}

func browseRecoveryDisk(query RecoveryDiskFileQuery, read guestRecoveryReader) (RecoveryDiskFilePage, error) {
	if !query.Valid() {
		return RecoveryDiskFilePage{}, ErrRecoveryAnalysisUnavailable
	}
	page := RecoveryDiskFilePage{Action: query.Action}
	switch query.Action {
	case "filesystems":
		var err error
		page.Filesystems, err = read.filesystems()
		return page, err
	case "directory":
		entries, err := read.directory(query.Device, query.guestPath())
		if err != nil {
			return page, err
		}
		start := min(query.Offset, len(entries))
		end := min(start+RecoveryFilePageSize, len(entries))
		page.Entries = entries[start:end]
		if end < len(entries) {
			page.NextOffset = end
		}
	case "entry":
		var raw []byte
		p := query.guestPath()
		if err := read([]string{"mount-ro", query.Device, "/", ":", "is-dir", p, "followsymlinks:false",
			":", "is-file", p, "followsymlinks:false"}, readGuestListing(&raw)); err != nil {
			return page, err
		}
		switch string(raw) {
		case "true\nfalse\n":
			page.Kind = "directory"
		case "false\ntrue\n":
			page.Kind = "file"
		case "false\nfalse\n":
			page.Kind = "other"
		default:
			return page, errors.New("invalid guest file type")
		}
	}
	return page, nil
}
