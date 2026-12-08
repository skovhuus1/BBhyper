package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"virtualization-platform/backup-engine"
)

const backupRestoreOffsiteUnit = "bbhyper-backup-restore-offsite@"
const backupRestoreFetchUnit = "bbhyper-backup-restore-fetch@"
const backupVMRestoreDownloads = "/var/lib/bbhyper/vm-restore-downloads"
const offsiteVMRestoreConverted = "converted.json"

func VMRestoreOffsiteReady() bool {
	return VMRestoreReady() && runtimeFile("/etc/systemd/system/"+backupRestoreOffsiteUnit+".service") == nil &&
		runtimeFile("/etc/systemd/system/"+backupRestoreFetchUnit+".service") == nil
}

func RunBackupVMRestoreFetch(ctx context.Context, id string) error {
	return withOffsiteVMRestoreRequest(ctx, id, func(job string, input backup.RestoreRequest) error {
		for _, name := range []string{"result.json", offsiteVMRestoreConverted} {
			_, err := readOffsiteVMRestoreResult(job, name, id, input)
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if backupRestoreWorkArmed(id, input) {
			return nil
		}
		work := filepath.Join(backupVMRestoreDownloads, id)
		if err := stageVerifiedOffsiteBackup(ctx, work, input.VerificationRequest); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			code := backupRestoreError(err)
			if err := os.RemoveAll(work); err != nil {
				fmt.Fprintln(os.Stderr, "clean failed offsite VM download:", err)
				code = "backup_restore_offsite_cleanup_failed"
			}
			return writePrivateJobRecord(job, "result.json", backup.RestoreStatus{State: "failed", ErrorCode: code})
		}
		return nil
	})
}

func completeOffsiteVMRestore(ctx context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	var status backup.RestoreStatus
	err := withOffsiteVMRestoreRequest(ctx, id, func(job string, saved backup.RestoreRequest) error {
		if saved != input {
			return ErrBackupJobConflict
		}
		var err error
		status, err = readOffsiteVMRestoreResult(job, offsiteVMRestoreConverted, id, input)
		switch {
		case errors.Is(err, os.ErrNotExist):
			status, err = vmRestoreResult(ctx, id, input)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// A repeated job can publish the same receipt after deleting the decrypted archive.
			if err := writePrivateJobRecord(job, offsiteVMRestoreConverted, status); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		return os.RemoveAll(filepath.Join(backupVMRestoreDownloads, id))
	})
	return status, err
}

func withOffsiteVMRestoreRequest(ctx context.Context, id string, work func(string, backup.RestoreRequest) error) error {
	if !ValidID(id) || !trustedImportDir(backupVMRestoreDownloads) || !trustedImportDir(backupRestoreJobs) {
		return ErrBackupJobUnavailable
	}
	job := filepath.Join(backupRestoreJobs, id)
	if !trustedImportDir(job) {
		return ErrBackupJobUnavailable
	}
	// Management must be able to poll while a large archive is being fetched.
	lock := filepath.Join(job, "offsite")
	if err := os.Mkdir(lock, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if !trustedImportDir(lock) {
		return ErrBackupJobConflict
	}
	return WithDefinitionLock(ctx, lock, true, func() error {
		var input backup.RestoreRequest
		if err := readPrivateJobRecord(job, "request.json", &input); err != nil {
			return err
		}
		if !input.Offsite || !input.Valid() {
			return ErrBackupJobConflict
		}
		return work(job, input)
	})
}

func readOffsiteVMRestoreResult(job, name, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	var status backup.RestoreStatus
	if err := readPrivateJobRecord(job, name, &status); err != nil {
		return status, err
	}
	if !restoreResultValid(id, input, status) {
		return status, ErrBackupJobConflict
	}
	return status, nil
}
