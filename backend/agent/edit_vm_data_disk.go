package agent

import (
	"context"
	"errors"

	"virtualization-platform/compute-engine"
)

func (input VMEdit) validDataDiskEdit(id string) bool {
	if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) {
		return false
	}
	if input.DataDiskController != nil {
		return input == (VMEdit{Revision: input.Revision, DataDiskController: input.DataDiskController})
	}
	return input.DataDiskGiB != nil && compute.ValidDiskGiB(*input.DataDiskGiB) &&
		input == (VMEdit{Revision: input.Revision, DataDiskGiB: input.DataDiskGiB})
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

func planLocalVMDataDisk(vm compute.Definition, input VMEditInput) (compute.VMDataDisk, error) {
	var free uint8
	for index, disk := range vm.DataDisks {
		if disk.ID == input.OperationID {
			if disk.SizeGiB != *input.DataDiskGiB {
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
	return compute.VMDataDisk{ID: input.OperationID, Slot: free, SizeGiB: *input.DataDiskGiB}, nil
}
