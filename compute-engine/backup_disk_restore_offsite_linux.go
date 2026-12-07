package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"virtualization-platform/backup-engine"
)

const backupDiskRestoreOffsiteUnit = "bbhyper-backup-disk-restore-offsite@"
const backupDiskRestoreFetchUnit = "bbhyper-backup-disk-restore-fetch@"
const backupDiskRestoreDownloads = "/var/lib/bbhyper/disk-restore-downloads"
const offsiteDiskRestoreConverted = "converted.json"

func BackupDiskRestoreOffsiteReady() bool {
	return BackupDiskRestoreStorageReady() &&
		runtimeFile("/etc/systemd/system/"+backupDiskRestoreOffsiteUnit+".service") == nil &&
		runtimeFile("/etc/systemd/system/"+backupDiskRestoreFetchUnit+".service") == nil
}

func RunBackupDiskRestoreFetch(ctx context.Context, id string) error {
	return withOffsiteDiskRestoreRequest(ctx, id, func(job string, input backup.DiskRestoreRequest) error {
		for _, name := range []string{"result.json", offsiteDiskRestoreConverted} {
			_, err := readOffsiteDiskRestoreResult(job, name, id, input)
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		work := filepath.Join(backupDiskRestoreDownloads, id)
		if err := stageVerifiedOffsiteBackup(ctx, work, input.VerificationRequest); err != nil {
			code := backupDiskRestoreError(err)
			if cleanupErr := os.RemoveAll(work); cleanupErr != nil {
				fmt.Fprintln(os.Stderr, "clean failed offsite disk download:", cleanupErr)
				code = "backup_disk_restore_offsite_cleanup_failed"
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return writePrivateJobRecord(job, "result.json", backup.DiskRestoreStatus{State: "failed", ErrorCode: code})
		}
		return nil
	})
}

func completeOffsiteDiskRestore(ctx context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	var status backup.DiskRestoreStatus
	err := withOffsiteDiskRestoreRequest(ctx, id, func(job string, saved backup.DiskRestoreRequest) error {
		if saved != input {
			return ErrBackupJobConflict
		}
		var err error
		status, err = readOffsiteDiskRestoreResult(job, offsiteDiskRestoreConverted, id, input)
		switch {
		case errors.Is(err, os.ErrNotExist):
			status = diskRestoreResult(ctx, id, input)
			if err := ctx.Err(); err != nil {
				return err
			}
			// Retain the receipt across a restart between removing decrypted data and reporting completion.
			if err := writePrivateJobRecord(job, offsiteDiskRestoreConverted, status); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		return os.RemoveAll(filepath.Join(backupDiskRestoreDownloads, id))
	})
	return status, err
}

func withOffsiteDiskRestoreRequest(ctx context.Context, id string, work func(string, backup.DiskRestoreRequest) error) error {
	if !ValidID(id) || !trustedImportDir(backupDiskRestoreDownloads) || !trustedImportDir(backupDiskRestoreJobs) {
		return ErrBackupJobUnavailable
	}
	job := filepath.Join(backupDiskRestoreJobs, id)
	if !trustedImportDir(job) {
		return ErrBackupJobUnavailable
	}
	// Polling the job uses a different lock and can continue during a large download.
	lock := filepath.Join(job, "offsite")
	if err := os.Mkdir(lock, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if !trustedImportDir(lock) {
		return ErrBackupJobConflict
	}
	return WithDefinitionLock(ctx, lock, true, func() error {
		var input backup.DiskRestoreRequest
		if err := readPrivateJobRecord(job, "request.json", &input); err != nil {
			return err
		}
		if !input.Offsite || !input.Valid() {
			return ErrBackupJobConflict
		}
		return work(job, input)
	})
}

func readOffsiteDiskRestoreResult(job, name, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	var status backup.DiskRestoreStatus
	if err := readPrivateJobRecord(job, name, &status); err != nil {
		return status, err
	}
	if status.State == "pending" || !status.Valid(id, input) {
		return status, ErrBackupJobConflict
	}
	return status, nil
}

func openBackupDiskRestoreSource(id string, input backup.DiskRestoreRequest) (*backup.Repository, error) {
	if !input.Offsite {
		return backup.OpenRegisteredRepository(input.RepositoryID)
	}
	work := filepath.Join(backupDiskRestoreDownloads, id)
	if !trustedImportDir(backupDiskRestoreDownloads) || !trustedImportDir(work) {
		return nil, ErrBackupJobUnavailable
	}
	return backup.OpenRepository(work)
}
