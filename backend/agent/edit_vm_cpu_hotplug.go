package agent

import (
	"context"
	"errors"
	"math"
	"runtime"

	"virtualization-platform/compute-engine"
)

func (input VMEdit) validCPUHotplug(id string) bool {
	if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) {
		return false
	}
	if input.CPUHotplugCapacity != nil {
		return input == (VMEdit{Revision: input.Revision, CPUHotplugCapacity: input.CPUHotplugCapacity})
	}
	return input.LiveVCPUs != nil && *input.LiveVCPUs > 0 &&
		input == (VMEdit{Revision: input.Revision, LiveVCPUs: input.LiveVCPUs})
}

func editCPUHotplugCapacity(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error),
) (VMEditResult, error) {
	want := *input.CPUHotplugCapacity
	if vm.LastEditID == input.OperationID {
		if vm.CPUHotplugCapacity != want {
			return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
		}
		return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, compute.SyncDefinitions(dir)
	}
	if vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	next, err := planCPUHotplugCapacity(vm, want, uint(runtime.NumCPU()))
	if err != nil {
		return VMEditResult{}, err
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

func planCPUHotplugCapacity(vm compute.Definition, want, hostCPUs uint) (compute.Definition, error) {
	if want != 0 && (want < vm.VCPUs || want > hostCPUs) {
		return compute.Definition{}, VMError{Code: "vm_cpu_hotplug_capacity"}
	}
	vm.CPUHotplugCapacity = want
	if vm.CPUTopology != (compute.CPUTopology{}) {
		perCore := uint64(vm.CPUTopology.Sockets) * uint64(vm.CPUTopology.Threads)
		if perCore == 0 || uint64(vm.MaxVCPUs())%perCore != 0 || uint64(vm.MaxVCPUs())/perCore > math.MaxUint16 {
			return compute.Definition{}, VMError{Code: "invalid_vm_cpu_topology"}
		}
		vm.CPUTopology.Cores = uint16(uint64(vm.MaxVCPUs()) / perCore)
	}
	if err := vm.Validate(); err != nil {
		return compute.Definition{}, VMError{Code: "invalid_vm_edit"}
	}
	return vm, nil
}

func editLiveCPUs(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	observe, apply func(context.Context, compute.Definition) error,
) (VMEditResult, error) {
	target := *input.LiveVCPUs
	replay := vm.LastEditID == input.OperationID
	if vm.CPUHotplugCapacity == 0 || vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{Code: "vm_cpu_hotplug_unsupported"}
	}
	if !replay && vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	if replay && vm.VCPUs != target {
		return VMEditResult{}, VMError{Code: "vm_edit_conflict"}
	}
	if target < vm.VCPUs || (!replay && target == vm.VCPUs) || target > vm.MaxVCPUs() || target > uint(runtime.NumCPU()) {
		return VMEditResult{}, VMError{Code: "vm_cpu_hotplug_capacity"}
	}
	if err := ensureVMStorageMoveIdle(dir, vm.ID); err != nil {
		return VMEditResult{}, err
	}
	if replay {
		if err := compute.SyncDefinitions(dir); err != nil {
			return VMEditResult{}, err
		}
	} else {
		if err := observe(ctx, vm); err != nil {
			return VMEditResult{}, cpuHotplugProbeError(err)
		}
		vm.VCPUs, vm.LastEditID = target, input.OperationID
		if err := compute.CommitEdit(dir, vm); err != nil {
			return VMEditResult{}, err
		}
	}
	// The saved count also applies on cold start. A retry reconciles any
	// remaining slots when QEMU applied only part of the expansion.
	if err := apply(ctx, vm); err != nil {
		return VMEditResult{}, VMError{Code: "vm_cpu_hotplug_pending"}
	}
	return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, nil
}

func cpuHotplugProbeError(err error) error {
	switch {
	case errors.Is(err, compute.ErrCPUHotplugUnsupported):
		return VMError{Code: "vm_cpu_hotplug_unsupported"}
	case errors.Is(err, compute.ErrCPUHotplugInactive):
		return VMError{Code: "vm_cpu_hotplug_inactive"}
	case errors.Is(err, compute.ErrCPUHotplugConflict):
		return VMError{Code: "vm_cpu_hotplug_conflict"}
	default:
		return err
	}
}
