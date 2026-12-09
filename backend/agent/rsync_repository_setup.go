package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestRsyncConnection(ctx context.Context, _ string, request backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error) {
	result, err := backup.TestRsyncConnection(ctx, request)
	return result, safeRsyncSetupError(err, "backup_rsync_connection_failed")
}

func (l Linux) RegisterRsyncRepository(ctx context.Context, _ string, request backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error) {
	result, err := backup.RegisterRsyncRepository(ctx, request)
	return result, safeRsyncSetupError(err, "backup_rsync_registration_failed")
}

func safeRsyncSetupError(err error, failure string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrRsyncHostKey):
		return VMError{"backup_rsync_host_key"}
	case errors.Is(err, backup.ErrRsyncPublication):
		return VMError{"backup_rsync_capabilities"}
	default:
		return VMError{failure}
	}
}

func backupRsyncTestHandler(agentID string, test func(context.Context, string, backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_rsync_connection", test,
		func(id string, input backup.RsyncConnectionRequest) bool { return id == agentID && input.ValidTest() },
		28*time.Second, backup.RsyncConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_rsync_connection_unavailable")
}

func backupRsyncRegistrationHandler(agentID string, register func(context.Context, string, backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_rsync_registration", register,
		func(id string, input backup.RsyncRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.RsyncConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_rsync_connection_unavailable")
}

func (c *Client) TestRsyncConnection(ctx context.Context, agentID string, input backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error) {
	if !ValidID(agentID) || !input.ValidTest() {
		return backup.RsyncRepositoryCheck{}, ErrProtocol
	}
	return c.runRsyncSetup(ctx, agentID, "/v1/backup-repository-rsync-test/", input, input.ProbeHostKey)
}

func (c *Client) RegisterRsyncRepository(ctx context.Context, agentID string, input backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.RsyncRepositoryCheck{}, ErrProtocol
	}
	return c.runRsyncSetup(ctx, agentID, "/v1/backup-repository-rsync-register/", input, false)
}

func (c *Client) runRsyncSetup(ctx context.Context, agentID, path string, input any, probe bool) (backup.RsyncRepositoryCheck, error) {
	var result backup.RsyncRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && ((probe && !result.ValidHostKeyProbe()) || (!probe && (!result.Ready || !result.ProbeCleaned))) {
		return backup.RsyncRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
