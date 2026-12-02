package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) CopyBackup(ctx context.Context, id string, input backup.CopyRequest) (backup.CopyStatus, error) {
	status, err := compute.DispatchBackupCopy(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_copy_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_copy_unavailable"}
	}
	return status, err
}

func backupCopyHandler(agentID string, copyPoint func(context.Context, string, backup.CopyRequest) (backup.CopyStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_copy", "backup_copy_unavailable", copyPoint, backup.CopyRequest.Valid)
}

func (c *Client) CopyBackup(ctx context.Context, agentID, jobID string, input backup.CopyRequest) (backup.CopyStatus, error) {
	var status backup.CopyStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-copies/"+jobID, input, &status)
	if err == nil && !status.Valid(input) {
		return backup.CopyStatus{}, ErrProtocol
	}
	return status, err
}
