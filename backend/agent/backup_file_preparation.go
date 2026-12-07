package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) PrepareBackupFiles(ctx context.Context, id string, input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
	status, err := compute.DispatchBackupFilePreparation(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_file_preparation_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_file_preparation_unavailable"}
	}
	return status, err
}

func backupFilePreparationHandler(agentID string,
	prepare func(context.Context, string, backup.VerificationRequest) (backup.FilePreparationStatus, error),
) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_file_preparation", "backup_file_preparation_unavailable", prepare,
		func(input backup.VerificationRequest) bool { return input.Valid() && input.Offsite })
}

func (c *Client) PrepareBackupFiles(ctx context.Context, agentID, jobID string, input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
	var status backup.FilePreparationStatus
	if !ValidID(jobID) || !input.Valid() || !input.Offsite {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-file-preparations/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		err = ErrProtocol
	}
	return status, err
}
