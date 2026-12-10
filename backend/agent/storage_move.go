package agent

import (
	"context"
	"errors"

	"virtualization-platform/compute-engine"
)

func ensureVMStorageMoveIdle(dir, id string) error {
	err := compute.EnsureVMStorageMoveIdle(dir, id)
	if errors.Is(err, compute.ErrVMBackupReplacementInProgress) {
		return VMError{Code: "backup_restore_replacement_in_progress"}
	}
	if errors.Is(err, compute.ErrDataDiskResizeInProgress) {
		return VMError{Code: "vm_data_disk_resize_in_progress"}
	}
	if errors.Is(err, compute.ErrDataDiskRemovalInProgress) {
		return VMError{Code: "vm_data_disk_remove_in_progress"}
	}
	if errors.Is(err, compute.ErrVMStorageMoveInProgress) {
		return VMError{Code: "vm_storage_move_in_progress"}
	}
	return err
}

func (l Linux) MoveVMStorage(ctx context.Context, id string, input compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
	result, err := compute.DispatchVMStorageMove(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrStorageMoveUnavailable):
		err = VMError{Code: "vm_storage_move_unavailable"}
	case errors.Is(err, compute.ErrStorageMoveConflict):
		err = VMError{Code: "vm_storage_move_conflict"}
	case errors.Is(err, compute.ErrLiveStorageMoveCommitted):
		err = VMError{Code: "vm_storage_live_cancel_committed"}
	}
	return result, err
}

func (c *Client) MoveVMStorage(ctx context.Context, agentID, id string, input compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
	var result compute.StorageMoveStatus
	if !input.Valid(id) {
		return result, VMError{Code: "invalid_vm_storage_move"}
	}
	if err := c.jsonOperation(ctx, agentID, "/v1/vm-storage-moves/"+id, input, &result); err != nil {
		return result, err
	}
	if !result.Valid(input) {
		return compute.StorageMoveStatus{}, ErrProtocol
	}
	return result, nil
}
