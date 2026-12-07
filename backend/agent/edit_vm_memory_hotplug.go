package agent

import (
	"context"
	"errors"

	"virtualization-platform/compute-engine"
)

func (input VMEdit) validMemoryHotplug(id string) bool {
	if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) {
		return false
	}
	if input.MemoryHotplugCapacityMiB != nil {
		return input == (VMEdit{Revision: input.Revision, MemoryHotplugCapacityMiB: input.MemoryHotplugCapacityMiB})
	}
	return input.LiveMemoryMiB != nil && *input.LiveMemoryMiB > 0 &&
		input == (VMEdit{Revision: input.Revision, LiveMemoryMiB: input.LiveMemoryMiB})
}

func editMemoryHotplugCapacity(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	want := *input.MemoryHotplugCapacityMiB
	if vm.LastEditID == input.OperationID {
		if vm.MemoryHotplug.CapacityMiB != want {
			return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
		}
		return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, compute.SyncDefinitions(dir)
	}
	if vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	if err := compute.CheckVMOwnership(ctx, vm); err != nil {
		return VMEditResult{}, VMError{Code: "vm_ownership_unconfirmed"}
	}
	next := vm
	switch {
	case want == 0:
		next.MemoryHotplug = compute.MemoryHotplug{}
	case want != vm.MemoryHotplug.CapacityMiB || vm.MemoryHotplug.FreeSlots() == 0:
		_, total := hostMemory()
		if total == nil || want > uint64(*total)>>20 {
			return VMEditResult{}, VMError{Code: "vm_memory_hotplug_capacity"}
		}
		next.MemoryHotplug = compute.MemoryHotplug{BaseMiB: vm.MemoryMiB, CapacityMiB: want}
	}
	if !next.MemoryHotplug.Valid(next.MemoryMiB) {
		return VMEditResult{}, VMError{Code: "vm_memory_hotplug_capacity"}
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
	next.LastEditID = input.OperationID
	if err := compute.CommitEdit(dir, next); err != nil {
		return VMEditResult{}, err
	}
	return VMEditResult{ID: next.ID, Revision: next.Revision()}, nil
}

func editLiveMemory(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	observe, apply func(context.Context, compute.Definition) error,
	commit func(context.Context, string, compute.Definition) error,
) (VMEditResult, error) {
	target := *input.LiveMemoryMiB
	replay := vm.LastEditID == input.OperationID
	if vm.MemoryHotplug.CapacityMiB == 0 || vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{Code: "vm_memory_hotplug_unsupported"}
	}
	if !replay && vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	if replay && vm.MemoryMiB != target {
		return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
	}
	if err := compute.CheckVMOwnership(ctx, vm); err != nil {
		return VMEditResult{}, VMError{Code: "vm_ownership_unconfirmed"}
	}
	if err := ensureVMStorageMoveIdle(dir, vm.ID); err != nil {
		return VMEditResult{}, err
	}
	if replay {
		if err := compute.SyncDefinitions(dir); err != nil {
			return VMEditResult{}, err
		}
	} else {
		layout, err := vm.MemoryHotplug.Expand(vm.MemoryMiB, target)
		if errors.Is(err, compute.ErrMemoryHotplugConflict) {
			return VMEditResult{}, VMError{Code: "vm_memory_hotplug_capacity"}
		}
		if err != nil {
			return VMEditResult{}, memoryHotplugProbeError(err)
		}
		used, total := hostMemory()
		if used == nil || total == nil || target-vm.MemoryMiB > uint64(*total-*used)>>20 {
			return VMEditResult{}, VMError{Code: "vm_memory_hotplug_host_memory"}
		}
		if err := observe(ctx, vm); err != nil {
			return VMEditResult{}, memoryHotplugProbeError(err)
		}
		vm.MemoryMiB, vm.MemoryHotplug, vm.LastEditID = target, layout, input.OperationID
		if err := commit(ctx, dir, vm); err != nil {
			return VMEditResult{}, memoryHotplugProbeError(err)
		}
	}
	if err := apply(ctx, vm); err != nil {
		return VMEditResult{}, VMError{Code: "vm_memory_hotplug_pending"}
	}
	return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, nil
}

func memoryHotplugProbeError(err error) error {
	switch {
	case errors.Is(err, compute.ErrMemoryHotplugUnsupported):
		return VMError{Code: "vm_memory_hotplug_unsupported"}
	case errors.Is(err, compute.ErrMemoryHotplugInactive):
		return VMError{Code: "vm_memory_hotplug_inactive"}
	case errors.Is(err, compute.ErrMemoryHotplugConflict):
		return VMError{Code: "vm_memory_hotplug_conflict"}
	case errors.Is(err, compute.ErrVMHAReserve), errors.Is(err, compute.ErrVMHAAdmissionUnavailable):
		return VMError{Code: "vm_memory_hotplug_ha_capacity"}
	default:
		return err
	}
}
