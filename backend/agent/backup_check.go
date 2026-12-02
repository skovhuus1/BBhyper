package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) CheckBackup(ctx context.Context, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	status, err := compute.DispatchBackupCheck(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_check_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_check_unavailable"}
	}
	return status, err
}

func backupCheckHandler(agentID string, check func(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_check", "backup_check_unavailable", check, backup.RestoreCheckRequest.Valid)
}

func (c *Client) CheckBackup(ctx context.Context, agentID, jobID string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	var status backup.RestoreCheckStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-checks/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		return backup.RestoreCheckStatus{}, ErrProtocol
	}
	return status, err
}
