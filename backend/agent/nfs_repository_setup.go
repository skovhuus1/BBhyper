package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestNFSConnection(ctx context.Context, _ string, request backup.NFSConnectionRequest) (backup.MountedRepositoryCheck, error) {
	result, err := backup.TestNFSConnection(ctx, request)
	return result, safeMountedSetupError(err, backup.ErrNFSConnection, "nfs", "connection_failed")
}

func (l Linux) RegisterNFSRepository(ctx context.Context, _ string, request backup.NFSRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	result, err := backup.RegisterNFSRepository(ctx, request)
	return result, safeMountedSetupError(err, backup.ErrNFSConnection, "nfs", "registration_failed")
}

func safeMountedSetupError(err, connectionFailure error, protocol, failure string) error {
	prefix := "backup_" + protocol + "_"
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrMountPublication):
		return VMError{prefix + "capabilities"}
	case errors.Is(err, connectionFailure):
		return VMError{prefix + "connection_failed"}
	default:
		return VMError{prefix + failure}
	}
}

func backupNFSTestHandler(agentID string, test func(context.Context, string, backup.NFSConnectionRequest) (backup.MountedRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_nfs_connection", test,
		func(id string, input backup.NFSConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.NFSConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_nfs_connection_unavailable")
}

func backupNFSRegistrationHandler(agentID string, register func(context.Context, string, backup.NFSRegistrationRequest) (backup.MountedRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_nfs_registration", register,
		func(id string, input backup.NFSRegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.NFSConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_nfs_connection_unavailable")
}

func (c *Client) TestNFSConnection(ctx context.Context, agentID string, input backup.NFSConnectionRequest) (backup.MountedRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.MountedRepositoryCheck{}, ErrProtocol
	}
	return c.runMountedSetup(ctx, agentID, "/v1/backup-repository-nfs-test/", input)
}

func (c *Client) RegisterNFSRepository(ctx context.Context, agentID string, input backup.NFSRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.MountedRepositoryCheck{}, ErrProtocol
	}
	return c.runMountedSetup(ctx, agentID, "/v1/backup-repository-nfs-register/", input)
}

func (c *Client) runMountedSetup(ctx context.Context, agentID, path string, input any) (backup.MountedRepositoryCheck, error) {
	var result backup.MountedRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && !result.Ready {
		return backup.MountedRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
