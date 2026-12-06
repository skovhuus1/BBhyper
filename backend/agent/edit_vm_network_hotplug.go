package agent

import (
	"context"
	"errors"
	"slices"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func (input VMEdit) validNetworkHotplug(id string) bool {
	if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) {
		return false
	}
	if input.NetworkHotplug != nil {
		return input == (VMEdit{Revision: input.Revision, NetworkHotplug: input.NetworkHotplug})
	}
	port := input.LiveNetworkAdapter
	return port != nil && port.Valid() && port.Generation != "" && port.Slot <= network.MaxAdditionalNetworkAdapterSlot &&
		port.EgressKBps == 0 && port.Policy == (network.GuestPolicy{}) &&
		input == (VMEdit{Revision: input.Revision, LiveNetworkAdapter: port})
}

func editLiveNetworkAdapter(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	observe func(context.Context, compute.Definition, network.VMPort) (bool, error),
	apply func(context.Context, compute.Definition, network.VMPort) error,
) (VMEditResult, error) {
	want := *input.LiveNetworkAdapter
	replay := vm.LastEditID == input.OperationID
	if !vm.NetworkHotplug || vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{Code: "vm_network_hotplug_unsupported"}
	}
	if !replay && vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	if err := ensureVMStorageMoveIdle(dir, vm.ID); err != nil {
		return VMEditResult{}, err
	}
	next, err := planLiveNetworkAdapter(vm, want, replay)
	if err != nil {
		return VMEditResult{}, err
	}
	if err := network.CheckVMGroup(network.GroupsDir, want.VLAN, want.Generation); err != nil {
		return VMEditResult{}, VMError{Code: "port_group_plan_changed"}
	}
	if replay {
		if err := compute.SyncDefinitions(dir); err != nil {
			return VMEditResult{}, err
		}
	} else {
		attached, err := observe(ctx, vm, want)
		if err != nil {
			return VMEditResult{}, newNetworkHotplugProbeError(err)
		}
		if attached {
			return VMEditResult{}, VMError{Code: "vm_network_hotplug_conflict"}
		}
		next.LastEditID = input.OperationID
		if err := compute.CommitEdit(dir, next); err != nil {
			return VMEditResult{}, err
		}
	}
	// The definition is the durable desired state. A worker able to retry
	// after a lost response checks the same slot instead of adding it twice.
	adapters := next.NetworkAdapters()
	index := slices.IndexFunc(adapters, func(adapter compute.VMNetworkAdapter) bool { return adapter.Slot == want.Slot })
	if index < 0 {
		return VMEditResult{}, VMError{Code: "invalid_vm_edit"}
	}
	if err := apply(ctx, next, adapters[index].VMPort); err != nil {
		return VMEditResult{}, VMError{Code: "vm_network_hotplug_pending"}
	}
	return VMEditResult{ID: next.ID, Revision: next.Revision()}, nil
}

func planLiveNetworkAdapter(vm compute.Definition, want network.VMPort, replay bool) (compute.Definition, error) {
	for _, adapter := range vm.NetworkAdapters() {
		if adapter.Slot == want.Slot {
			if replay && adapter.VLAN == want.VLAN && adapter.Generation == want.Generation && adapter.Model.Effective() == compute.NICVirtIO {
				return vm, nil
			}
			return compute.Definition{}, VMError{Code: "vm_network_hotplug_conflict"}
		}
	}
	if replay {
		return compute.Definition{}, VMError{Code: "vm_edit_conflict"}
	}
	if vm.BootOrder != "" {
		for _, adapter := range vm.NetworkAdapters() {
			if adapter.Connected() {
				if want.Slot < adapter.Slot {
					return compute.Definition{}, VMError{Code: "vm_network_hotplug_boot_order"}
				}
				break
			}
		}
	}
	if want.Slot == 0 {
		vm.NetworkVLAN, vm.NetworkGeneration = want.VLAN, want.Generation
		vm.NICModel = compute.NICVirtIO
	} else {
		configuration, err := compute.NewVMAdditionalNetworkAdapters(append(vm.AdditionalNetworkAdapters.Items(),
			compute.VMNetworkAdapter{VMPort: want, Model: compute.NICVirtIO}))
		if err != nil {
			return compute.Definition{}, VMError{Code: "invalid_vm_edit"}
		}
		vm.SetAdditionalNetworkAdapters(configuration)
	}
	if err := vm.Validate(); err != nil {
		return compute.Definition{}, VMError{Code: "invalid_vm_edit"}
	}
	return vm, nil
}

func newNetworkHotplugProbeError(err error) error {
	switch {
	case errors.Is(err, compute.ErrNetworkHotplugUnsupported):
		return VMError{Code: "vm_network_hotplug_unsupported"}
	case errors.Is(err, compute.ErrNetworkHotplugConflict):
		return VMError{Code: "vm_network_hotplug_conflict"}
	case errors.Is(err, compute.ErrNetworkHotplugInactive):
		return VMError{Code: "vm_network_hotplug_inactive"}
	default:
		return err
	}
}
