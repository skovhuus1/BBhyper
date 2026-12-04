package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const backupCopyUnit = "bbhyper-backup-copy@"
const backupRemoteCopyUnit = "bbhyper-backup-copy-remote@"
const backupCopyJobs = DefinitionsDir + "/.backup-copies"

func VMBackupCopyReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupCopyUnit+".service") == nil
}

func DispatchBackupCopy(ctx context.Context, id string, input backup.CopyRequest) (backup.CopyStatus, error) {
	if !input.Valid() {
		return backup.CopyStatus{}, ErrBackupJobConflict
	}
	unit := backupCopyUnit
	if backup.IsManagedOffsiteRepository(input.RepositoryID) || backup.IsManagedOffsiteRepository(input.DestinationRepositoryID) {
		unit = backupRemoteCopyUnit
	}
	return dispatchBackupJob(ctx, backupCopyJobs, unit, id, input, backup.CopyStatus{State: "pending"},
		func(status backup.CopyStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunBackupCopy(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupCopyJobs, id, backup.CopyRequest.Valid,
		func(input backup.CopyRequest, status backup.CopyStatus) bool {
			return status.State != "pending" && status.Valid(input)
		},
		func(input backup.CopyRequest) (backup.CopyStatus, error) {
			receipt, err := backup.CopyManagedPoint(ctx, input)
			if err == nil {
				return backup.CopyStatus{State: "completed", Receipt: &receipt}, nil
			}
			if errors.Is(err, backup.ErrBusy) {
				return backup.CopyStatus{}, err
			}
			return backup.CopyStatus{State: "failed", ErrorCode: backupCopyError(err)}, nil
		})
}

func backupCopyError(err error) string {
	if code := tapeOperationError(err); code != "" {
		return code
	}
	switch {
	case errors.Is(err, backup.ErrRepositoryCapacity):
		return "backup_repository_capacity"
	case errors.Is(err, backup.ErrSFTPHostKey):
		return "backup_sftp_host_key"
	case errors.Is(err, backup.ErrSFTPStorage):
		return "backup_sftp_capabilities"
	case errors.Is(err, backup.ErrWebDAVPublication):
		return "backup_webdav_capabilities"
	case errors.Is(err, backup.ErrFTPSPublication):
		return "backup_ftps_capabilities"
	case errors.Is(err, backup.ErrRsyncHostKey):
		return "backup_rsync_host_key"
	case errors.Is(err, backup.ErrRsyncPublication):
		return "backup_rsync_capabilities"
	case errors.Is(err, backup.ErrS3ObjectLock):
		return "backup_s3_object_lock"
	case errors.Is(err, backup.ErrSFTPRepository), errors.Is(err, backup.ErrBackupMount), errors.Is(err, backup.ErrS3Repository), errors.Is(err, backup.ErrWebDAVRepository), errors.Is(err, backup.ErrFTPSRepository), errors.Is(err, backup.ErrRsyncRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrExist):
		return "backup_copy_conflict"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_copy_failed"
	}
}
