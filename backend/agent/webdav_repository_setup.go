package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestWebDAVConnection(ctx context.Context, _ string, request backup.WebDAVConnectionRequest) (backup.WebDAVRepositoryCheck, error) {
	result, err := backup.TestWebDAVConnection(ctx, request)
	return result, safeWebDAVSetupError(err, "backup_webdav_connection_failed")
}

func (l Linux) RegisterWebDAVRepository(ctx context.Context, _ string, request backup.WebDAVRegistrationRequest) (backup.WebDAVRepositoryCheck, error) {
	result, err := backup.RegisterWebDAVRepository(ctx, request)
	return result, safeWebDAVSetupError(err, "backup_webdav_registration_failed")
}

func safeWebDAVSetupError(err error, failure string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrWebDAVPublication):
		return VMError{"backup_webdav_capabilities"}
	default:
		return VMError{failure}
	}
}

func backupWebDAVTestHandler(agentID string, test func(context.Context, string, backup.WebDAVConnectionRequest) (backup.WebDAVRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_webdav_connection", test,
		func(id string, input backup.WebDAVConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.WebDAVConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_webdav_connection_unavailable")
}

func backupWebDAVRegistrationHandler(agentID string, register func(context.Context, string, backup.WebDAVRegistrationRequest) (backup.WebDAVRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_webdav_registration", register,
		func(id string, input backup.WebDAVRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.WebDAVConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_webdav_connection_unavailable")
}

func (c *Client) TestWebDAVConnection(ctx context.Context, agentID string, input backup.WebDAVConnectionRequest) (backup.WebDAVRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.WebDAVRepositoryCheck{}, ErrProtocol
	}
	return c.runWebDAVSetup(ctx, agentID, "/v1/backup-repository-webdav-test/", input)
}

func (c *Client) RegisterWebDAVRepository(ctx context.Context, agentID string, input backup.WebDAVRegistrationRequest) (backup.WebDAVRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.WebDAVRepositoryCheck{}, ErrProtocol
	}
	return c.runWebDAVSetup(ctx, agentID, "/v1/backup-repository-webdav-register/", input)
}

func (c *Client) runWebDAVSetup(ctx context.Context, agentID, path string, input any) (backup.WebDAVRepositoryCheck, error) {
	var result backup.WebDAVRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && (!result.Ready || !result.ProbeCleaned) {
		return backup.WebDAVRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
