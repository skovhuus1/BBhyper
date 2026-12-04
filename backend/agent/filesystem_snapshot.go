package agent

import (
	"context"
	"errors"
	"net/http"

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
			if id != input.VMID {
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
	err := c.jsonOperation(ctx, agentID, "/v1/filesystem-snapshot-restores/"+input.VMID, input, &status)
	if err == nil && !status.Valid(input) {
		return compute.FilesystemSnapshotRestoreStatus{}, ErrProtocol
	}
	return status, err
}
