package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"virtualization-platform/backup-engine"
)

const backupVerifyUnit = "bbhyper-backup-verify@"
const backupOffsiteVerifyUnit = "bbhyper-backup-verify-offsite@"
const backupVerifyJobs = DefinitionsDir + "/.backup-verifications"

func VMBackupOffsiteVerificationReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupOffsiteVerifyUnit+".service") == nil
}

func DispatchBackupVerification(ctx context.Context, id string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	if !input.Valid() {
		return backup.VerificationStatus{}, ErrBackupJobConflict
	}
	unit := backupVerifyUnit
	if input.Offsite {
		unit = backupOffsiteVerifyUnit
	}
	return dispatchBackupJob(ctx, backupVerifyJobs, unit, id, input, backup.VerificationStatus{State: "pending"},
		func(status backup.VerificationStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunBackupVerification(ctx context.Context, id string, offsite bool) error {
	return runBackupJob(ctx, backupVerifyJobs, id, func(input backup.VerificationRequest) bool {
		return input.Valid() && input.Offsite == offsite
	},
		func(input backup.VerificationRequest, status backup.VerificationStatus) bool {
			return status.State != "pending" && status.Valid(input)
		},
		func(input backup.VerificationRequest) (backup.VerificationStatus, error) {
			receipt, err := backup.VerifyManagedPoint(ctx, input)
			if err == nil {
				return backup.VerificationStatus{State: "completed", Receipt: &receipt}, nil
			}
			return backup.VerificationStatus{State: "failed", ErrorCode: backupVerificationError(err)}, nil
		})
}

func backupVerificationError(err error) string {
	if code := tapeOperationError(err); code != "" {
		return code
	}
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrSFTPHostKey):
		return "backup_sftp_host_key"
	case errors.Is(err, backup.ErrRsyncHostKey):
		return "backup_rsync_host_key"
	case errors.Is(err, backup.ErrS3ObjectLock):
		return "backup_s3_object_lock"
	case errors.Is(err, backup.ErrManagedRepository), errors.Is(err, backup.ErrSFTPRepository), errors.Is(err, backup.ErrBackupMount), errors.Is(err, backup.ErrS3Repository), errors.Is(err, backup.ErrWebDAVRepository), errors.Is(err, backup.ErrFTPSRepository), errors.Is(err, backup.ErrRsyncRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_verify_failed"
	}
}
