package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) RestoreBackup(ctx context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	status, err := compute.DispatchBackupRestore(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_restore_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_restore_unavailable"}
	}
	return status, err
}

func backupRestoreHandler(agentID string, restore func(context.Context, string, backup.RestoreRequest) (backup.RestoreStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_restore", "backup_restore_unavailable", restore, backup.RestoreRequest.Valid)
}

func (c *Client) RestoreBackup(ctx context.Context, agentID, jobID string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	var status backup.RestoreStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-restores/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		return backup.RestoreStatus{}, ErrProtocol
	}
	return status, err
}
