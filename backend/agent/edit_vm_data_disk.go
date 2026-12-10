package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

type VMDataDiskConnectionEdit struct {
	DiskID string `json:"diskId"`
	Action string `json:"action"`
}

func (input VMEdit) validDataDiskEdit(id string) bool {
	if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) {
		return false
	}
	if input.DataDiskController != nil {
		return input == (VMEdit{Revision: input.Revision, DataDiskController: input.DataDiskController})
	}
	if change := input.DataDiskConnection; change != nil {
		return ValidID(change.DiskID) && change.DiskID != id && (change.Action == "connect" || change.Action == "disconnect") &&
			input == (VMEdit{Revision: input.Revision, DataDiskConnection: change})
	}
	if transfer := input.DataDiskTransfer; transfer != nil {
		return transfer.Valid(id) && input == (VMEdit{Revision: input.Revision, DataDiskTransfer: transfer})
	}
	if removal := input.DataDiskRemoval; removal != nil {
		return removal.Valid(id) && input == (VMEdit{Revision: input.Revision, DataDiskRemoval: removal})
	}
	return input.DataDiskGiB != nil && compute.ValidDiskGiB(*input.DataDiskGiB) &&
		(input.DataDiskStorageID == "" || backup.ValidID(input.DataDiskStorageID)) &&
		input == (VMEdit{Revision: input.Revision, DataDiskGiB: input.DataDiskGiB, DataDiskStorageID: input.DataDiskStorageID})
}

func editVMDataDiskRemoval(ctx context.Context, dir, vmID string, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	revision, err := compute.RemoveVMDataDisk(ctx, dir, compute.VMDataDiskRemovalSpec{
		VMDataDiskRemoval: *input.DataDiskRemoval, VMID: vmID, Revision: input.Revision, OperationID: input.OperationID,
	}, stateOf)
	switch {
	case errors.Is(err, compute.ErrDataDiskRemovalPending):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_pending"}
	case errors.Is(err, compute.ErrDataDiskRemovalInProgress):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_in_progress"}
	case errors.Is(err, compute.ErrDataDiskRemovalConflict):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_conflict"}
	case errors.Is(err, compute.ErrDataDiskRemovalConnected):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_connected"}
	case errors.Is(err, compute.ErrDataDiskRemovalActive):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_active"}
	case errors.Is(err, compute.ErrDataDiskRemovalSnapshots):
		return VMEditResult{}, VMError{Code: "vm_data_disk_remove_snapshots"}
	case errors.Is(err, compute.ErrDataDiskRemovalProtected):
		return VMEditResult{}, VMError{Code: "vm_delete_protected"}
	case errors.Is(err, compute.ErrVMDataDiskUnsupported):
		return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
	case errors.Is(err, compute.ErrVMDataDiskUnavailable):
		return VMEditResult{}, VMError{Code: "vm_data_disk_file_unavailable"}
	case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
		return VMEditResult{}, VMError{Code: "backup_restore_replacement_in_progress"}
	case errors.Is(err, compute.ErrVMStorageMoveInProgress):
		return VMEditResult{}, VMError{Code: "vm_storage_move_in_progress"}
	case err != nil:
		return VMEditResult{}, err
	}
	return VMEditResult{ID: vmID, Revision: revision}, nil
}

func editVMDataDiskTransfer(ctx context.Context, dir, vmID string, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	revision, err := compute.TransferVMDataDisk(ctx, dir, compute.VMDataDiskTransferSpec{
		VMDataDiskTransfer: *input.DataDiskTransfer, TargetVMID: vmID, TargetRevision: input.Revision, OperationID: input.OperationID,
	}, stateOf)
	switch {
	case errors.Is(err, compute.ErrVMDataDiskTransferPending):
		return VMEditResult{}, VMError{Code: "vm_data_disk_transfer_pending"}
	case errors.Is(err, compute.ErrVMDataDiskTransferConflict):
		return VMEditResult{}, VMError{Code: "vm_data_disk_transfer_conflict"}
	case errors.Is(err, compute.ErrVMDataDiskTransferAttached):
		return VMEditResult{}, VMError{Code: "vm_data_disk_transfer_attached"}
	case errors.Is(err, compute.ErrVMDataDiskTransferMount):
		return VMEditResult{}, VMError{Code: "vm_data_disk_transfer_mount"}
	case errors.Is(err, compute.ErrVMDataDiskTransferSlots):
		return VMEditResult{}, VMError{Code: "vm_data_disk_slots_full"}
	case errors.Is(err, compute.ErrVMDataDiskInactive):
		return VMEditResult{}, VMError{Code: "vm_data_disk_transfer_active"}
	case errors.Is(err, compute.ErrVMDataDiskUnsupported):
		return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
	case errors.Is(err, compute.ErrVMDataDiskUnavailable):
		return VMEditResult{}, VMError{Code: "vm_data_disk_file_unavailable"}
	case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
		return VMEditResult{}, VMError{Code: "backup_restore_replacement_in_progress"}
	case errors.Is(err, compute.ErrVMStorageMoveInProgress):
		return VMEditResult{}, VMError{Code: "vm_storage_move_in_progress"}
	case err != nil:
		return VMEditResult{}, err
	}
	return VMEditResult{ID: vmID, Revision: revision}, nil
}

func editDataDiskController(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	want := *input.DataDiskController
	if vm.LastEditID == input.OperationID {
		if vm.DataDiskController != want {
			return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
		}
		return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, compute.SyncDefinitions(dir)
	}
	if vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	if !want && vm.DataDisks != (compute.VMDataDisks{}) {
		return VMEditResult{}, VMError{Code: "vm_data_disk_controller_in_use"}
	}
	if want && vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
	}
	if err := compute.CheckVMOwnership(ctx, vm); err != nil {
		return VMEditResult{}, VMError{Code: "vm_ownership_unconfirmed"}
	}
	if err := ensureVMStorageMoveIdle(dir, vm.ID); err != nil {
		return VMEditResult{}, err
	}
	state, err := stateOf(ctx, vm.ID)
	if err != nil {
		return VMEditResult{}, err
	}
	if state != "stopped" && state != "failed" {
		return VMEditResult{}, VMError{Code: "vm_edit_active"}
	}
	vm.DataDiskController, vm.LastEditID = want, input.OperationID
	if err := compute.CommitEdit(dir, vm); err != nil {
		return VMEditResult{}, err
	}
	return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, nil
}

func editVMDataDisk(ctx context.Context, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
	attach func(context.Context, compute.Definition, compute.VMDataDisk, string) (compute.Definition, error),
) (VMEditResult, error) {
	if vm.Clustered() {
		return VMEditResult{}, VMError{Code: "vm_data_disk_local_only"}
	}
	if vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
	}
	disk, err := planLocalVMDataDisk(vm, input)
	if err != nil {
		return VMEditResult{}, err
	}
	if disk.Disconnected {
		// A replay of the original creation must respect later disconnection.
		return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, nil
	}
	state, err := stateOf(ctx, vm.ID)
	if err != nil {
		return VMEditResult{}, err
	}
	switch state {
	case "stopped", "failed":
		vm.DataDiskController = true
	case "running":
		if !vm.DataDiskController {
			return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
		}
	default:
		return VMEditResult{}, VMError{Code: "vm_data_disk_inactive"}
	}

	saved, err := attach(ctx, vm, disk, state)
	if err != nil {
		var code string
		switch {
		case errors.Is(err, compute.ErrVMDataDiskPending):
			code = "vm_data_disk_pending"
		case errors.Is(err, compute.ErrVMDataDiskUnsupported):
			code = "vm_data_disk_unsupported"
		case errors.Is(err, compute.ErrVMDataDiskConflict):
			code = "vm_data_disk_conflict"
		case errors.Is(err, compute.ErrVMDataDiskInactive):
			code = "vm_data_disk_inactive"
		case errors.Is(err, compute.ErrDiskCapacity):
			code = "vm_disk_capacity"
		case errors.Is(err, backup.ErrLocalBackupStorage):
			code = "vm_data_disk_storage_unavailable"
		case errors.Is(err, compute.ErrVMOwnership):
			code = "vm_ownership_unconfirmed"
		case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
			code = "backup_restore_replacement_in_progress"
		case errors.Is(err, compute.ErrVMStorageMoveInProgress):
			code = "vm_storage_move_in_progress"
		default:
			return VMEditResult{}, err
		}
		return VMEditResult{}, VMError{Code: code}
	}
	return VMEditResult{ID: saved.ID, Revision: saved.Revision()}, nil
}

func editVMDataDiskConnection(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	change := input.DataDiskConnection
	connect := change.Action == "connect"
	if vm.LastEditID == input.OperationID {
		for _, disk := range vm.DataDisks {
			if disk.ID == change.DiskID && disk.Disconnected == !connect {
				return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, compute.SyncDefinitions(dir)
			}
		}
		return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
	}
	if vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	state, err := stateOf(ctx, vm.ID)
	if err != nil {
		return VMEditResult{}, err
	}
	saved, err := compute.SetVMDataDiskConnection(ctx, dir, "/var/lib", vm, change.DiskID, input.OperationID, state, connect)
	switch {
	case errors.Is(err, compute.ErrVMDataDiskInactive):
		return VMEditResult{}, VMError{Code: "vm_edit_active"}
	case errors.Is(err, compute.ErrVMDataDiskUnsupported):
		return VMEditResult{}, VMError{Code: "vm_data_disk_unsupported"}
	case errors.Is(err, compute.ErrVMDataDiskUnavailable):
		return VMEditResult{}, VMError{Code: "vm_data_disk_file_unavailable"}
	case errors.Is(err, compute.ErrVMDataDiskConflict):
		return VMEditResult{}, VMError{Code: "vm_data_disk_conflict"}
	case errors.Is(err, compute.ErrVMOwnership):
		return VMEditResult{}, VMError{Code: "vm_ownership_unconfirmed"}
	case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
		return VMEditResult{}, VMError{Code: "backup_restore_replacement_in_progress"}
	case errors.Is(err, compute.ErrVMStorageMoveInProgress):
		return VMEditResult{}, VMError{Code: "vm_storage_move_in_progress"}
	case err != nil:
		return VMEditResult{}, err
	}
	return VMEditResult{ID: saved.ID, Revision: saved.Revision()}, nil
}

func planLocalVMDataDisk(vm compute.Definition, input VMEditInput) (compute.VMDataDisk, error) {
	var free uint8
	for index, disk := range vm.DataDisks {
		if disk.ID == input.OperationID {
			if disk.SizeGiB != *input.DataDiskGiB || disk.StorageID != input.DataDiskStorageID {
				return compute.VMDataDisk{}, VMError{Code: "vm_edit_conflict"}
			}
			return disk, nil
		}
		if free == 0 && disk == (compute.VMDataDisk{}) {
			free = uint8(index + 1)
		}
	}
	if vm.Revision() != input.Revision {
		return compute.VMDataDisk{}, VMError{Code: "vm_revision_changed"}
	}
	if free == 0 {
		return compute.VMDataDisk{}, VMError{Code: "vm_data_disk_slots_full"}
	}
	disk := compute.VMDataDisk{ID: input.OperationID, Slot: free, SizeGiB: *input.DataDiskGiB, StorageID: input.DataDiskStorageID}
	if disk.StorageID != "" {
		generation := sha256.Sum256([]byte("bbhyper-vm-data-disk/" + vm.ID + "/" + disk.ID))
		disk.StorageGeneration = hex.EncodeToString(generation[:])
	}
	return disk, nil
}
