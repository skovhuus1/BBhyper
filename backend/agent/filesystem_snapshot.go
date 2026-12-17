package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"virtualization-platform/compute-engine"
)

func (l Linux) FilesystemSnapshot(ctx context.Context, id string, input compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
	status, err := compute.DispatchFilesystemSnapshot(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		return status, VMError{Code: "snapshot_rotation_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		return status, VMError{Code: "snapshot_guest_unavailable"}
	default:
		return status, err
	}
}

func filesystemSnapshotHandler(agentID string, run func(context.Context, string, compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_snapshot_rotation", "snapshot_guest_unavailable", run, compute.FilesystemSnapshotRequest.Valid)
}

func (c *Client) FilesystemSnapshot(ctx context.Context, agentID, jobID string, input compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
	var status compute.FilesystemSnapshotStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/filesystem-snapshot-jobs/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		return compute.FilesystemSnapshotStatus{}, ErrProtocol
	}
	return status, err
}

func (l Linux) RestoreFilesystemSnapshot(ctx context.Context, id string, input compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
	status, err := compute.DispatchFilesystemSnapshotRestore(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "snapshot_restore_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "snapshot_restore_unavailable"}
	}
	return status, err
}

func filesystemSnapshotRestoreHandler(agentID string, restore func(context.Context, string, compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_snapshot_restore", "snapshot_restore_unavailable",
		func(ctx context.Context, id string, input compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
			if id != input.OperationID() {
				return compute.FilesystemSnapshotRestoreStatus{}, VMError{Code: "snapshot_restore_conflict"}
			}
			return restore(ctx, id, input)
		}, compute.FilesystemSnapshotRestoreRequest.Valid)
}

func (c *Client) RestoreFilesystemSnapshot(ctx context.Context, agentID string, input compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
	var status compute.FilesystemSnapshotRestoreStatus
	if !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/filesystem-snapshot-restores/"+input.OperationID(), input, &status)
	if err == nil && !status.Valid(input) {
		return compute.FilesystemSnapshotRestoreStatus{}, ErrProtocol
	}
	return status, err
}

func (l Linux) FilesystemSnapshotCatalog(ctx context.Context, _ string, query compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error) {
	catalog, err := compute.ReadFilesystemSnapshotCatalog(ctx, query)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return catalog, VMError{Code: "snapshot_restore_source_missing"}
	case errors.Is(err, compute.ErrBackupSourceChanged), errors.Is(err, compute.ErrPowerState):
		return catalog, VMError{Code: "snapshot_restore_source_changed"}
	default:
		if err != nil {
			slog.Warn("read filesystem snapshot generations", "vm", query.VMID, "error", err.Error())
		}
		return catalog, err
	}
}

func filesystemSnapshotCatalogHandler(agentID string, read func(context.Context, string, compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error)) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 2), "invalid_snapshot_catalog", read,
		func(id string, input compute.FilesystemSnapshotCatalogQuery) bool {
			return id == input.VMID && input.Valid()
		}, 10*time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{Code: "snapshot_restore_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) FilesystemSnapshotCatalog(ctx context.Context, agentID string, query compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error) {
	var result compute.FilesystemSnapshotCatalog
	if !query.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/filesystem-snapshot-catalog/"+query.VMID, query, &result, 3<<20)
	if err == nil && !result.Valid(query) {
		return compute.FilesystemSnapshotCatalog{}, ErrProtocol
	}
	return result, err
}
