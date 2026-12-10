package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/compute-engine"
)

func (l Linux) ReplicateLocalDisk(ctx context.Context, id string, input compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error) {
	status, err := compute.DispatchLocalReplication(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: compute.LocalReplicationConflict}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: compute.LocalReplicationUnavailable}
	}
	return status, err
}

func localReplicationHandler(agentID string, replicate func(context.Context, string, compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_vm_replication", compute.LocalReplicationUnavailable, replicate, compute.LocalReplicationSpec.Valid)
}

func (c *Client) ReplicateLocalDisk(ctx context.Context, agentID, jobID string, input compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error) {
	var status compute.LocalReplicationStatus
	if jobID != input.OperationID || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/local-replications/"+jobID, input, &status)
	if err == nil && !status.Valid(input) {
		return compute.LocalReplicationStatus{}, ErrProtocol
	}
	return status, err
}
