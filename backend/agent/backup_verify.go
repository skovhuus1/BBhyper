package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) VerifyBackup(ctx context.Context, id string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	status, err := compute.DispatchBackupVerification(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_verify_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_verify_unavailable"}
	}
	return status, err
}

func backupVerificationHandler(agentID string, verify func(context.Context, string, backup.VerificationRequest) (backup.VerificationStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_verification", "backup_verify_unavailable", verify, backup.VerificationRequest.Valid)
}

func backupOperationHandler[T, R any](agentID, invalid, unavailable string, perform func(context.Context, string, T) (R, error), validate func(T) bool) http.HandlerFunc {
	handler := operationHandler(agentID, make(chan struct{}, 2), invalid, perform,
		func(_ string, input T) bool { return validate(input) })
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{Code: unavailable})
			return
		}
		handler(w, r)
	}
}

func (c *Client) VerifyBackup(ctx context.Context, agentID, jobID string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	var status backup.VerificationStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-verifications/"+jobID, input, &status)
	if err == nil && !status.Valid(input) {
		return backup.VerificationStatus{}, ErrProtocol
	}
	return status, err
}
