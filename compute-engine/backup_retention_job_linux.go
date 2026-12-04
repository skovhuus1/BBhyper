package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"virtualization-platform/backup-engine"
)

const backupRetentionUnit = "bbhyper-backup-retention@"
const backupRetentionJobs = DefinitionsDir + "/.backup-retention"

func VMBackupRetentionReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupRetentionUnit+".service") == nil
}

func DispatchBackupRetention(ctx context.Context, id string, input backup.RetentionRequest) (backup.RetentionStatus, error) {
	if !input.Valid() {
		return backup.RetentionStatus{}, ErrBackupJobConflict
	}
	return dispatchBackupJob(ctx, backupRetentionJobs, backupRetentionUnit, id, input, backup.RetentionStatus{State: "pending"},
		func(status backup.RetentionStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunBackupRetention(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupRetentionJobs, id, backup.RetentionRequest.Valid,
		func(input backup.RetentionRequest, status backup.RetentionStatus) bool {
			return status.State != "pending" && status.Valid(input)
		},
		func(input backup.RetentionRequest) (backup.RetentionStatus, error) {
			receipt, err := backup.RunManagedRetention(ctx, input)
			if err == nil {
				return backup.RetentionStatus{State: "completed", Receipt: &receipt}, nil
			}
			// A competing repository operation or an interrupted service can be retried
			// with the same request and approval when management polls the agent.
			if errors.Is(err, backup.ErrBusy) || ctx.Err() != nil {
				return backup.RetentionStatus{}, err
			}
			code := backupRetentionError(err)
			if code == "" {
				return backup.RetentionStatus{}, err
			}
			return backup.RetentionStatus{State: "failed", ErrorCode: code}, nil
		})
}

func backupRetentionError(err error) string {
	switch {
	case errors.Is(err, backup.ErrRetentionChanged):
		return "backup_retention_changed"
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrManagedRepository), errors.Is(err, backup.ErrRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	default:
		fmt.Fprintln(os.Stderr, err)
		return ""
	}
}
