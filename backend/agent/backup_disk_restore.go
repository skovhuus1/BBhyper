package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) RestoreBackupDisk(ctx context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	status, err := compute.DispatchBackupDiskRestore(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_disk_restore_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_disk_restore_unavailable"}
	}
	return status, err
}

func backupDiskRestoreHandler(agentID string,
	restore func(context.Context, string, backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error),
) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_disk_restore", "backup_disk_restore_unavailable", restore, backup.DiskRestoreRequest.Valid)
}

func (c *Client) RestoreBackupDisk(ctx context.Context, agentID, jobID string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	var status backup.DiskRestoreStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-disk-restores/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		err = ErrProtocol
	}
	return status, err
}
