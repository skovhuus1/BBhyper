package compute

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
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
			return errors.New("file recovery requires a standalone QCOW2 disk")
		}
		view, err := openReadOnlyDiskView(operation, openDiskImport{file: file, info: before}, "qcow2", "")
		if err != nil {
			return err
		}
		guestDisk := guestRecoveryDisk{format: "raw", socketDirectory: view.work}
		err = runGuestRecovery(operation, guestDisk, operations, consume)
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
