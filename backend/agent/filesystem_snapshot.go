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
