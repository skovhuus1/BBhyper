package agent

import (
	"context"
	"log/slog"
	"time"

	"virtualization-platform/compute-engine"
)

func (l Linux) ReadRecoveryDisks(ctx context.Context, _ string, _ struct{}) (compute.RecoveryDiskInventory, error) {
	result, err := compute.ReadRecoveryDisks(ctx)
	if err != nil {
		slog.Warn("Cannot read recovery disks", "error", err)
		return compute.RecoveryDiskInventory{}, VMError{"recovery_disks_unavailable"}
	}
	return result, nil
}

func (c *Client) ReadRecoveryDisks(ctx context.Context, agentID string) (compute.RecoveryDiskInventory, error) {
	if !ValidID(agentID) {
		return compute.RecoveryDiskInventory{}, VMError{"invalid_recovery_disks"}
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var result compute.RecoveryDiskInventory
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/storage/"+agentID+"/recovery-disks",
		struct{}{}, &result, 8*1024*1024); err != nil {
		return compute.RecoveryDiskInventory{}, err
	}
	if !result.Valid() {
		return compute.RecoveryDiskInventory{}, ErrProtocol
	}
	return result, nil
}
