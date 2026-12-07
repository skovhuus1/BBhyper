package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"virtualization-platform/backup-engine"
)

const backupRemoteCheckUnit = "bbhyper-backup-check-remote@"
const backupCheckFetchUnit = "bbhyper-backup-check-fetch@"
const restoreDownloadWork = "/var/lib/bbhyper/restore-downloads"
const remoteCheckReport = "remote-report.json"

func VMBackupRemoteCheckReady() bool {
	return VMBackupCheckReady() && runtimeFile("/etc/systemd/system/"+backupRemoteCheckUnit+".service") == nil &&
		runtimeFile("/etc/systemd/system/"+backupCheckFetchUnit+".service") == nil
}

func RunBackupCheckFetch(ctx context.Context, id string) error {
	if !ValidID(id) || !trustedImportDir(restoreDownloadWork) || !trustedImportDir(backupCheckJobs) {
		return ErrBackupJobUnavailable
	}
	dir := filepath.Join(backupCheckJobs, id)
	if !trustedImportDir(dir) {
		return ErrBackupJobUnavailable
	}
	return WithDefinitionLock(ctx, backupCheckJobs, true, func() error {
		var input backup.RestoreCheckRequest
		if err := readPrivateJobRecord(dir, "request.json", &input); err != nil {
			return err
		}
		if !input.Valid() {
			return ErrBackupJobConflict
		}
		work := filepath.Join(restoreDownloadWork, "run-"+id)
		for _, record := range []string{"result.json", remoteCheckReport} {
			if _, err := loadRemoteCheckStatus(dir, record, id, input); !errors.Is(err, os.ErrNotExist) {
				if err != nil {
					return err
				}
				return os.RemoveAll(work)
			}
		}
		var err error
		if !VMBackupRemoteCheckReady() {
			err = ErrBackupJobUnavailable
		} else {
			err = stageVerifiedOffsiteBackup(ctx, work, input.VerificationRequest)
		}
		if err == nil {
			return nil
		}
		code := restoreCheckFailure(err, "")
		if errors.Is(err, ErrBackupJobUnavailable) {
			code = "backup_check_unavailable"
		}
		if removeErr := os.RemoveAll(work); removeErr != nil {
			fmt.Fprintln(os.Stderr, "clean downloaded restore point:", removeErr)
			code = "backup_check_cleanup_failed"
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return writePrivateJobRecord(dir, "result.json", backup.RestoreCheckStatus{State: "failed", ErrorCode: code})
	})
}

func stageVerifiedOffsiteBackup(ctx context.Context, work string, source backup.VerificationRequest) error {
	if !source.Offsite || !source.Valid() {
		return ErrBackupJobConflict
	}
	if err := os.Mkdir(work, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if !trustedImportDir(work) {
		return ErrBackupJobConflict
	}
	if err := backup.Initialize(work); err != nil {
		return err
	}
	destination, err := backup.OpenRepository(work)
	if err != nil {
		return err
	}
	defer destination.Close()
	return backup.DownloadManagedOffsitePoint(ctx, source, destination)
}

func RunRemoteBackupCheck(ctx context.Context, id string) error {
	return runManagedBackupCheck(ctx, id, checkDownloadedBackup)
}

func ReleaseBackupCheckDownload(ctx context.Context, id string) error {
	if !ValidID(id) || !trustedImportDir(restoreDownloadWork) || !trustedImportDir(backupCheckJobs) {
		return ErrBackupJobUnavailable
	}
	return WithDefinitionLock(ctx, backupCheckJobs, true, func() error {
		return os.RemoveAll(filepath.Join(restoreDownloadWork, "run-"+id))
	})
}

func checkDownloadedBackup(ctx context.Context, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	dir := filepath.Join(backupCheckJobs, id)
	status, err := loadRemoteCheckStatus(dir, remoteCheckReport, id, input)
	if !errors.Is(err, os.ErrNotExist) {
		return status, err
	}
	if !trustedImportDir(restoreDownloadWork) {
		return backup.RestoreCheckStatus{}, ErrBackupJobUnavailable
	}
	work := filepath.Join(restoreDownloadWork, "run-"+id)
	report, checkErr := bootDownloadedPoint(ctx, work, id, input)
	removeErr := os.RemoveAll(work)
	if removeErr != nil {
		fmt.Fprintln(os.Stderr, "clean downloaded restore point:", removeErr)
		report.CleanupCompleted = false
		if checkErr == nil {
			report.ErrorCode = "backup_check_cleanup_failed"
		}
	}
	if err := ctx.Err(); err != nil {
		return backup.RestoreCheckStatus{}, err
	}
	if checkErr != nil {
		reportCode := restoreCheckFailure(checkErr, "")
		if removeErr != nil {
			reportCode = "backup_check_cleanup_failed"
		} else if errors.Is(checkErr, ErrBackupJobUnavailable) {
			reportCode = "backup_check_unavailable"
		}
		status = backup.RestoreCheckStatus{State: "failed", ErrorCode: reportCode}
	} else {
		status = backupCheckStatus(report)
	}
	if !status.Valid(id, input) {
		return backup.RestoreCheckStatus{}, ErrBackupJobConflict
	}
	return status, writePrivateJobRecord(dir, remoteCheckReport, status)
}

func bootDownloadedPoint(ctx context.Context, work, id string, input backup.RestoreCheckRequest) (backup.RestoreReport, error) {
	if !VMBackupRemoteCheckReady() {
		return backup.RestoreReport{}, ErrBackupJobUnavailable
	}
	source, err := backup.OpenRepository(work)
	if err != nil {
		return backup.RestoreReport{}, err
	}
	defer source.Close()
	point, err := source.OpenPoint(input.PointID)
	if err != nil {
		return backup.RestoreReport{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return backup.RestoreReport{}, backup.ErrIntegrity
	}
	return executeBackupCheck(ctx, id, input, point), nil
}

func loadRemoteCheckStatus(dir, name, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	var status backup.RestoreCheckStatus
	if err := readPrivateJobRecord(dir, name, &status); err != nil {
		return status, err
	}
	if status.State == "pending" || !status.Valid(id, input) {
		return backup.RestoreCheckStatus{}, ErrBackupJobConflict
	}
	return status, nil
}
