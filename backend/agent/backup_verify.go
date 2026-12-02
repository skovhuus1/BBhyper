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
	case errors.Is(err, compute.ErrBackupVerifyConflict):
		err = VMError{Code: "backup_verify_conflict"}
	case errors.Is(err, compute.ErrBackupVerifyUnavailable):
		err = VMError{Code: "backup_verify_unavailable"}
	}
	return status, err
}

func backupVerificationHandler(agentID string, verify func(context.Context, string, backup.VerificationRequest) (backup.VerificationStatus, error)) http.HandlerFunc {
	handler := operationHandler(agentID, make(chan struct{}, 2), "invalid_backup_verification", verify,
		func(_ string, input backup.VerificationRequest) bool { return input.Valid() })
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{Code: "backup_verify_unavailable"})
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
