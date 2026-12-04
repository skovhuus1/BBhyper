package agent

import (
	"context"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestSMBConnection(ctx context.Context, _ string, request backup.SMBConnectionRequest) (backup.MountedRepositoryCheck, error) {
	result, err := backup.TestSMBConnection(ctx, request)
	return result, safeMountedSetupError(err, backup.ErrSMBConnection, "smb", "connection_failed")
}

func (l Linux) RegisterSMBRepository(ctx context.Context, _ string, request backup.SMBRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	result, err := backup.RegisterSMBRepository(ctx, request)
	return result, safeMountedSetupError(err, backup.ErrSMBConnection, "smb", "registration_failed")
}

func backupSMBTestHandler(agentID string, test func(context.Context, string, backup.SMBConnectionRequest) (backup.MountedRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_smb_connection", test,
		func(id string, input backup.SMBConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.SMBConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_smb_connection_unavailable")
}

func backupSMBRegistrationHandler(agentID string, register func(context.Context, string, backup.SMBRegistrationRequest) (backup.MountedRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_smb_registration", register,
		func(id string, input backup.SMBRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.SMBConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_smb_connection_unavailable")
}

func (c *Client) TestSMBConnection(ctx context.Context, agentID string, input backup.SMBConnectionRequest) (backup.MountedRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.MountedRepositoryCheck{}, ErrProtocol
	}
	return c.runMountedSetup(ctx, agentID, "/v1/backup-repository-smb-test/", input)
}

func (c *Client) RegisterSMBRepository(ctx context.Context, agentID string, input backup.SMBRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.MountedRepositoryCheck{}, ErrProtocol
	}
	return c.runMountedSetup(ctx, agentID, "/v1/backup-repository-smb-register/", input)
}
