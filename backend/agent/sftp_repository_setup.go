package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestSFTPConnection(ctx context.Context, _ string, request backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error) {
	result, err := backup.TestSFTPConnection(ctx, request)
	return result, safeSFTPSetupError(err, "backup_sftp_connection_failed")
}

func (l Linux) RegisterSFTPRepository(ctx context.Context, _ string, request backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
	result, err := backup.RegisterSFTPRepository(ctx, request)
	return result, safeSFTPSetupError(err, "backup_sftp_registration_failed")
}

func safeSFTPSetupError(err error, failure string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrSFTPHostKey):
		return VMError{"backup_sftp_host_key"}
	case errors.Is(err, backup.ErrSFTPStorage):
		return VMError{"backup_sftp_capabilities"}
	default:
		return VMError{failure}
	}
}

func backupSFTPTestHandler(agentID string, test func(context.Context, string, backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_sftp_connection", test,
		func(id string, input backup.SFTPConnectionRequest) bool { return id == agentID && input.ValidTest() },
		28*time.Second, backup.SFTPConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_sftp_connection_unavailable")
}

func backupSFTPRegistrationHandler(agentID string, register func(context.Context, string, backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_sftp_registration", register,
		func(id string, input backup.SFTPRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.SFTPConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_sftp_connection_unavailable")
}

func (c *Client) TestSFTPConnection(ctx context.Context, agentID string, input backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error) {
	if !ValidID(agentID) || !input.ValidTest() {
		return backup.SFTPRepositoryCheck{}, ErrProtocol
	}
	return c.runSFTPSetup(ctx, agentID, "/v1/backup-repository-sftp-test/", input, input.ProbeHostKey)
}

func (c *Client) RegisterSFTPRepository(ctx context.Context, agentID string, input backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.SFTPRepositoryCheck{}, ErrProtocol
	}
	return c.runSFTPSetup(ctx, agentID, "/v1/backup-repository-sftp-register/", input, false)
}

func (c *Client) runSFTPSetup(ctx context.Context, agentID, path string, input any, probe bool) (backup.SFTPRepositoryCheck, error) {
	var result backup.SFTPRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && ((probe && !result.ValidHostKeyProbe()) || (!probe && !result.Ready)) {
		return backup.SFTPRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
