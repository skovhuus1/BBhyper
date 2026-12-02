package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"virtualization-platform/backup-engine"
)

const backupVerifyUnit = "bbhyper-backup-verify@"
const backupVerifyJobs = DefinitionsDir + "/.backup-verifications"

func DispatchBackupVerification(ctx context.Context, id string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	if !input.Valid() {
		return backup.VerificationStatus{}, ErrBackupJobConflict
	}
	return dispatchBackupJob(ctx, backupVerifyJobs, backupVerifyUnit, id, input, backup.VerificationStatus{State: "pending"},
		func(status backup.VerificationStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunBackupVerification(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupVerifyJobs, id, backup.VerificationRequest.Valid,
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
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_verify_failed"
	}
}
