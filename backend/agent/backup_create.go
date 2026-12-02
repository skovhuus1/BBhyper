package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) CreateBackup(ctx context.Context, id string, input backup.CreationRequest) (backup.CreationStatus, error) {
	status, err := compute.DispatchBackupCreation(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_create_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_create_unavailable"}
	}
	return status, err
}

func backupCreationHandler(agentID string, create func(context.Context, string, backup.CreationRequest) (backup.CreationStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_creation", "backup_create_unavailable", create, backup.CreationRequest.Valid)
}

func (c *Client) CreateBackup(ctx context.Context, agentID, jobID string, input backup.CreationRequest) (backup.CreationStatus, error) {
	var status backup.CreationStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-creations/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		return backup.CreationStatus{}, ErrProtocol
	}
	return status, err
}
