package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestS3Connection(ctx context.Context, _ string, request backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
	result, err := backup.TestS3Connection(ctx, request)
	if errors.Is(err, backup.ErrS3ObjectLock) {
		return result, VMError{"backup_s3_object_lock"}
	}
	if err != nil {
		return result, VMError{"backup_s3_connection_failed"}
	}
	return result, nil
}

func (l Linux) RegisterS3Repository(ctx context.Context, _ string, request backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error) {
	result, err := backup.RegisterS3Repository(ctx, request)
	if errors.Is(err, backup.ErrS3ObjectLock) {
		return result, VMError{"backup_s3_object_lock"}
	}
	if err != nil {
		return result, VMError{"backup_s3_registration_failed"}
	}
	return result, nil
}

func backupS3TestHandler(agentID string, test func(context.Context, string, backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_s3_connection", test,
		func(id string, input backup.S3ConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.S3ConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_s3_connection_unavailable")
}

func backupS3RegistrationHandler(agentID string, register func(context.Context, string, backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_s3_registration", register,
		func(id string, input backup.S3RegistrationRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.S3ConnectionRequestLimit)
	return requireRepositorySetupController(handler, "backup_s3_connection_unavailable")
}

func requireRepositorySetupController(handler http.HandlerFunc, unavailable string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{unavailable})
			return
		}
		handler(w, r)
	}
}

func (c *Client) TestS3Connection(ctx context.Context, agentID string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.S3RepositoryCheck{}, ErrProtocol
	}
	return c.runS3Setup(ctx, agentID, "/v1/backup-repository-s3-test/", input)
}

func (c *Client) RegisterS3Repository(ctx context.Context, agentID string, input backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.S3RepositoryCheck{}, ErrProtocol
	}
	return c.runS3Setup(ctx, agentID, "/v1/backup-repository-s3-register/", input)
}

func (c *Client) runS3Setup(ctx context.Context, agentID, path string, input any) (backup.S3RepositoryCheck, error) {
	var result backup.S3RepositoryCheck
	err := c.jsonOperation(ctx, agentID, path+agentID, input, &result)
	if err == nil && !result.Ready {
		return backup.S3RepositoryCheck{}, ErrProtocol
	}
	return result, err
}
