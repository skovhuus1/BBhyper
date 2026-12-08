package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"virtualization-platform/compute-engine"
)

func (l Linux) BackupMount(ctx context.Context, _ string, operation compute.BackupMountOperation) (compute.BackupMountStatus, error) {
	result, err := compute.ApplyBackupMountOperation(ctx, operation)
	if errors.Is(err, compute.ErrBackupJobConflict) {
		return result, VMError{Code: "backup_mount_conflict"}
	}
	if err != nil {
		slog.Warn("Cannot manage backup mount", "error", err, "operation", operation.Action)
		return result, VMError{Code: "backup_mount_unavailable"}
	}
	return result, nil
}

func backupMountHandler(agentID string,
	perform func(context.Context, string, compute.BackupMountOperation) (compute.BackupMountStatus, error),
) http.HandlerFunc {
	handler := operationHandler(agentID, make(chan struct{}, 4), "invalid_backup_mount", perform,
		func(id string, input compute.BackupMountOperation) bool { return id == agentID && input.Valid() })
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{Code: "backup_mount_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) BackupMount(ctx context.Context, agentID string, operation compute.BackupMountOperation) (compute.BackupMountStatus, error) {
	var result compute.BackupMountStatus
	if !ValidID(agentID) || !operation.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/storage/"+agentID+"/backup-point-mounts", operation, &result)
	if err == nil && !result.Valid(operation.ID) {
		return compute.BackupMountStatus{}, ErrProtocol
	}
	return result, err
}
