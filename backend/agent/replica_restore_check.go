package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) CheckReplicaRestore(ctx context.Context, id string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	status, err := compute.DispatchReplicaRestoreCheck(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_check_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_check_unavailable"}
	}
	return status, err
}

func replicaRestoreCheckHandler(agentID string, check func(context.Context, string, backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_check", "backup_check_unavailable", check, backup.ReplicaRestoreCheckRequest.Valid)
}

func (c *Client) CheckReplicaRestore(ctx context.Context, agentID, jobID string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	var status backup.ReplicaRestoreCheckStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/replica-restore-checks/"+jobID, input, &status)
	if err == nil && !status.Valid(jobID, input) {
		return backup.ReplicaRestoreCheckStatus{}, ErrProtocol
	}
	return status, err
}

func (l Linux) CheckReplicaNetwork(ctx context.Context, id string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	status, err := compute.DispatchReplicaNetworkExercise(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_check_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_check_unavailable"}
	}
	return status, err
}

func replicaNetworkExerciseHandler(agentID string, check func(context.Context, string, backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error)) http.HandlerFunc {
	return boundedBackupOperationHandler(agentID, "invalid_backup_check", "backup_check_unavailable",
		check, backup.ReplicaNetworkExerciseRequest.Valid, backup.ReplicaNetworkExerciseRecordLimit)
}

func (c *Client) CheckReplicaNetwork(ctx context.Context, agentID, jobID string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	var status backup.ReplicaNetworkExerciseStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/replica-network-exercises/"+jobID,
		input, &status, backup.ReplicaNetworkExerciseRecordLimit)
	if err == nil && !status.Valid(input) {
		return backup.ReplicaNetworkExerciseStatus{}, ErrProtocol
	}
	return status, err
}
