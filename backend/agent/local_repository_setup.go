package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) ListLocalBackupStorage(ctx context.Context, _ string, _ struct{}) ([]backup.LocalBackupStorage, error) {
	result, err := backup.LocalBackupStorageChoices(ctx)
	return result, safeLocalBackupError(err, "backup_local_storage_unavailable")
}

func (l Linux) TestLocalRepository(ctx context.Context, _ string, request backup.LocalRepositoryRequest) (backup.LocalRepositoryCheck, error) {
	result, err := backup.TestLocalRepository(ctx, request)
	return result, safeLocalBackupError(err, "backup_local_connection_failed")
}

func (l Linux) RegisterLocalRepository(ctx context.Context, _ string, request backup.LocalRepositoryRegistration) (backup.LocalRepositoryCheck, error) {
	result, err := backup.RegisterLocalRepository(ctx, request)
	return result, safeLocalBackupError(err, "backup_local_registration_failed")
}

func safeLocalBackupError(err error, failure string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, backup.ErrLocalBackupStorage):
		return VMError{"backup_local_storage_unavailable"}
	case errors.Is(err, backup.ErrRepositoryCapacity):
		return VMError{"backup_repository_capacity"}
	default:
		return VMError{failure}
	}
}

func localBackupStorageHandler(agentID string, list func(context.Context, string, struct{}) ([]backup.LocalBackupStorage, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_local_storage", list,
		func(id string, _ struct{}) bool { return id == agentID }, 10*time.Second, 1024)
	return requireRepositorySetupController(handler, "backup_local_storage_unavailable")
}

func localBackupTestHandler(agentID string, test func(context.Context, string, backup.LocalRepositoryRequest) (backup.LocalRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_local_connection", test,
		func(id string, input backup.LocalRepositoryRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.LocalRepositoryRequestLimit)
	return requireRepositorySetupController(handler, "backup_local_storage_unavailable")
}

func localBackupRegistrationHandler(agentID string, register func(context.Context, string, backup.LocalRepositoryRegistration) (backup.LocalRepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_local_registration", register,
		func(id string, input backup.LocalRepositoryRegistration) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.LocalRepositoryRequestLimit)
	return requireRepositorySetupController(handler, "backup_local_storage_unavailable")
}

func (c *Client) ListLocalBackupStorage(ctx context.Context, agentID string) ([]backup.LocalBackupStorage, error) {
	if !ValidID(agentID) {
		return nil, ErrProtocol
	}
	var result []backup.LocalBackupStorage
	if err := c.jsonOperation(ctx, agentID, "/v1/backup-repository-local-storage/"+agentID, struct{}{}, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, ErrProtocol
	}
	seen := make(map[string]bool, len(result))
	for _, entry := range result {
		if !entry.Valid() || seen[entry.ID] {
			return nil, ErrProtocol
		}
		seen[entry.ID] = true
	}
	return result, nil
}

func (c *Client) TestLocalRepository(ctx context.Context, agentID string, input backup.LocalRepositoryRequest) (backup.LocalRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.LocalRepositoryCheck{}, ErrProtocol
	}
	return c.runLocalRepositorySetup(ctx, agentID, "/v1/backup-repository-local-test/", input)
}

func (c *Client) RegisterLocalRepository(ctx context.Context, agentID string, input backup.LocalRepositoryRegistration) (backup.LocalRepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.LocalRepositoryCheck{}, ErrProtocol
	}
	return c.runLocalRepositorySetup(ctx, agentID, "/v1/backup-repository-local-register/", input)
}

func (c *Client) runLocalRepositorySetup(ctx context.Context, agentID, path string, input any) (backup.LocalRepositoryCheck, error) {
	var result backup.LocalRepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && (!result.Ready || !result.ProbeCleaned) {
		return backup.LocalRepositoryCheck{}, ErrProtocol
	}
	return result, err
}
