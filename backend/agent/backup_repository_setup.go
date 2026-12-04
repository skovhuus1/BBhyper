package agent

import (
	"context"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) TestS3Connection(ctx context.Context, _ string, request backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
	result, err := backup.TestS3Connection(ctx, request)
	if err != nil {
		return result, VMError{"backup_s3_connection_failed"}
	}
	return result, nil
}

func backupS3TestHandler(agentID string, test func(context.Context, string, backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_s3_connection", test,
		func(id string, input backup.S3ConnectionRequest) bool { return id == agentID && input.Valid() },
		28*time.Second, backup.S3ConnectionRequestLimit)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"backup_s3_connection_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) TestS3Connection(ctx context.Context, agentID string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
	var result backup.S3RepositoryCheck
	if !ValidID(agentID) || !input.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-repository-s3-test/"+agentID, input, &result)
	if err == nil && !result.Ready {
		return backup.S3RepositoryCheck{}, ErrProtocol
	}
	return result, err
}
