package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestFTPSConnection(ctx context.Context, _ string, request backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error) {
	result, err := backup.TestFTPSConnection(ctx, request)
	return result, safeFTPSSetupError(err, "backup_ftps_connection_failed")
}

func (l Linux) RegisterFTPSRepository(ctx context.Context, _ string, request backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error) {
	result, err := backup.RegisterFTPSRepository(ctx, request)
	return result, safeFTPSSetupError(err, "backup_ftps_registration_failed")
}

func safeFTPSSetupError(err error, failure string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrFTPSPublication):
		return VMError{"backup_ftps_capabilities"}
	default:
		return VMError{failure}
	}
}

func backupFTPSTestHandler(agentID string, test func(context.Context, string, backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_ftps_connection", test,
		func(id string, input backup.FTPSConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.FTPSConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_ftps_connection_unavailable")
}

func backupFTPSRegistrationHandler(agentID string, register func(context.Context, string, backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_ftps_registration", register,
		func(id string, input backup.FTPSRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.FTPSConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_ftps_connection_unavailable")
}

func (c *Client) TestFTPSConnection(ctx context.Context, agentID string, input backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.FTPSRepositoryCheck{}, ErrProtocol
	}
	return c.runFTPSSetup(ctx, agentID, "/v1/backup-repository-ftps-test/", input)
}

func (c *Client) RegisterFTPSRepository(ctx context.Context, agentID string, input backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.FTPSRepositoryCheck{}, ErrProtocol
	}
	return c.runFTPSSetup(ctx, agentID, "/v1/backup-repository-ftps-register/", input)
}

func (c *Client) runFTPSSetup(ctx context.Context, agentID, path string, input any) (backup.FTPSRepositoryCheck, error) {
	var result backup.FTPSRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && (!result.Ready || !result.ProbeCleaned) {
		return backup.FTPSRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
