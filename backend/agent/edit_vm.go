package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strings"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type VMEdit struct {
	Revision                   string                               `json:"revision"`
	Name                       string                               `json:"name"`
	VCPUs                      uint                                 `json:"vcpus"`
	MemoryMiB                  uint64                               `json:"memoryMiB"`
	NetworkVLAN                uint16                               `json:"networkVlan"`
	NetworkGeneration          string                               `json:"networkGeneration,omitempty"`
	AdditionalNetworkAdapters  *compute.VMAdditionalNetworkAdapters `json:"additionalNetworkAdapters,omitempty"`
	NetworkHotplug             *bool                                `json:"networkHotplug,omitempty"`
	LiveNetworkAdapter         *network.VMPort                      `json:"liveNetworkAdapter,omitempty"`
	NetworkAdapterSlot         uint8                                `json:"networkAdapterSlot,omitempty"`
	NetworkEgressKBps          *uint32                              `json:"networkEgressKBps,omitempty"`
	NetworkRateOnly            bool                                 `json:"networkRateOnly,omitempty"`
	NetworkPolicyOnly          bool                                 `json:"networkPolicyOnly,omitempty"`
	GuestPolicy                *network.GuestPolicy                 `json:"guestPolicy,omitempty"`
	CPUTopology                *compute.CPUTopology                 `json:"cpuTopology,omitempty"`
	CPUPolicy                  *compute.CPUPolicy                   `json:"cpuPolicy,omitempty"`
	StartPolicy                *VMStartPolicyEdit                   `json:"startPolicy,omitempty"`
	GuestAgentEnabled          *bool                                `json:"guestAgentEnabled,omitempty"`
	BootOrder                  *compute.BootOrder                   `json:"bootOrder,omitempty"`
	Protection                 *compute.VMProtection                `json:"protection,omitempty"`
	StoragePolicy              *VMStoragePolicyEdit                 `json:"storagePolicy,omitempty"`
	NICModel                   *compute.VMNICModel                  `json:"nicModel,omitempty"`
	NestedVirtualization       *bool                                `json:"nestedVirtualization,omitempty"`
	MemoryBalloonMinimumMiB    *uint64                              `json:"memoryBalloonMinimumMiB,omitempty"`
	MemoryTargetMiB            *uint64                              `json:"memoryTargetMiB,omitempty"`
	MemoryHotplugCapacityMiB   *uint64                              `json:"memoryHotplugCapacityMiB,omitempty"`
	LiveMemoryMiB              *uint64                              `json:"liveMemoryMiB,omitempty"`
	DataDiskController         *bool                                `json:"dataDiskController,omitempty"`
	DataDiskGiB                *uint64                              `json:"dataDiskGiB,omitempty"`
	DataDiskStorageID          string                               `json:"dataDiskStorageId,omitempty"`
	DataDiskConnection         *VMDataDiskConnectionEdit            `json:"dataDiskConnection,omitempty"`
	DataDiskTransfer           *compute.VMDataDiskTransfer          `json:"dataDiskTransfer,omitempty"`
	DataDiskRemoval            *compute.VMDataDiskRemoval           `json:"dataDiskRemoval,omitempty"`
	CPUHotplugCapacity         *uint                                `json:"cpuHotplugCapacity,omitempty"`
	ExpectedCPUHotplugCapacity *uint                                `json:"expectedCpuHotplugCapacity,omitempty"`
	LiveVCPUs                  *uint                                `json:"liveVcpus,omitempty"`
}

type VMStartPolicyEdit struct {
	Autostart    bool                         `json:"autostart"`
	DelaySeconds uint16                       `json:"delaySeconds"`
	Dependencies *compute.VMStartDependencies `json:"dependencies,omitempty"`
}

// An omitted edit preserves the assignment. An empty ID removes it.
type VMStoragePolicyEdit struct {
	ID        string              `json:"id"`
	Revision  int64               `json:"revision,omitempty"`
	Placement *VMStoragePlacement `json:"placement,omitempty"`
}

func (input VMStoragePolicyEdit) valid() bool {
	if input.ID == "" {
		return input.Revision == 0 && input.Placement == nil
	}
	return ValidID(input.ID) && input.Revision > 0 &&
		(input.Placement == nil || input.Placement.Policy.Valid() &&
			input.Placement.Policy.ID == input.ID && input.Placement.Policy.Revision == input.Revision &&
			storage.ValidZFSGUID(input.Placement.PoolGUID))
}

func (input VMEdit) networkOnly() bool {
	return input.NetworkRateOnly || input.NetworkPolicyOnly || input.AdditionalNetworkAdapters != nil ||
		input.NetworkHotplug != nil || input.LiveNetworkAdapter != nil
}

func (input VMEdit) Valid(id string) bool {
	if input.DataDiskController != nil || input.DataDiskGiB != nil || input.DataDiskStorageID != "" ||
		input.DataDiskConnection != nil || input.DataDiskTransfer != nil || input.DataDiskRemoval != nil {
		return input.validDataDiskEdit(id)
	}
	if input.MemoryHotplugCapacityMiB != nil || input.LiveMemoryMiB != nil {
		return input.validMemoryHotplug(id)
	}
	if input.CPUHotplugCapacity != nil || input.LiveVCPUs != nil {
		return input.validCPUHotplug(id)
	}
	if input.NetworkHotplug != nil || input.LiveNetworkAdapter != nil {
		return input.validNetworkHotplug(id)
	}
	if input.MemoryTargetMiB != nil {
		return ValidID(id) && compute.ValidMediaDigest(input.Revision) && *input.MemoryTargetMiB > 0 &&
			input == (VMEdit{Revision: input.Revision, MemoryTargetMiB: input.MemoryTargetMiB})
	}
	if adapters := input.AdditionalNetworkAdapters; adapters != nil {
		if !ValidID(id) || !compute.ValidMediaDigest(input.Revision) || !adapters.Valid() ||
			input != (VMEdit{Revision: input.Revision, AdditionalNetworkAdapters: adapters}) {
			return false
		}
		for _, adapter := range adapters.Items() {
			if adapter.EgressKBps != 0 || adapter.Policy != (network.GuestPolicy{}) {
				return false
			}
		}
		return true
	}
	if input.networkOnly() {
		rateOnly := input.NetworkRateOnly && !input.NetworkPolicyOnly && input.GuestPolicy == nil &&
			input.NetworkEgressKBps != nil && *input.NetworkEgressKBps <= network.MaxGuestEgressKBps
		policyOnly := input.NetworkPolicyOnly && !input.NetworkRateOnly && input.NetworkEgressKBps == nil &&
			input.GuestPolicy != nil && input.GuestPolicy.Valid()
		return ValidID(id) && compute.ValidMediaDigest(input.Revision) && (rateOnly || policyOnly) &&
			input.NetworkAdapterSlot <= network.MaxAdditionalNetworkAdapterSlot &&
			input.Name == "" && input.VCPUs == 0 && input.MemoryMiB == 0 && input.NetworkVLAN == 0 &&
			input.NetworkGeneration == "" && input.GuestAgentEnabled == nil && input.BootOrder == nil &&
			input.Protection == nil && input.StoragePolicy == nil && input.CPUTopology == nil && input.CPUPolicy == nil && input.NICModel == nil &&
			input.StartPolicy == nil && input.NestedVirtualization == nil && input.MemoryBalloonMinimumMiB == nil && input.ExpectedCPUHotplugCapacity == nil
	}
	if input.GuestPolicy != nil || input.NetworkAdapterSlot != 0 {
		return false
	}
	base := compute.Definition{ID: id, Version: compute.Version, DiskGiB: 1}
	if input.ExpectedCPUHotplugCapacity != nil {
		if *input.ExpectedCPUHotplugCapacity == 0 || input.CPUTopology == nil {
			return false
		}
		base.CPUHotplugCapacity = *input.ExpectedCPUHotplugCapacity
	}
	machine := input.apply(base)
	return compute.ValidMediaDigest(input.Revision) && machine.Validate() == nil &&
		(input.StoragePolicy == nil || input.StoragePolicy.valid()) && (input.CPUPolicy == nil || input.CPUPolicy.Weight != 0)
}

func (input VMEdit) apply(machine compute.Definition) compute.Definition {
	if input.NetworkHotplug != nil {
		machine.NetworkHotplug = *input.NetworkHotplug
	}
	if input.NetworkEgressKBps != nil && input.NetworkAdapterSlot == 0 {
		machine.NetworkEgressKBps = *input.NetworkEgressKBps
	}
	if input.GuestPolicy != nil && input.NetworkAdapterSlot == 0 {
		machine.SetGuestPolicy(*input.GuestPolicy)
	}
	if input.networkOnly() {
		return machine
	}
	if machine.MemoryHotplug.CapacityMiB != 0 && machine.MemoryMiB != input.MemoryMiB {
		machine.MemoryHotplug = compute.MemoryHotplug{
			BaseMiB: input.MemoryMiB, CapacityMiB: machine.MemoryHotplug.CapacityMiB,
		}
	}
	machine.Name, machine.VCPUs, machine.MemoryMiB = strings.TrimSpace(input.Name), input.VCPUs, input.MemoryMiB
	if input.MemoryBalloonMinimumMiB != nil {
		machine.MemoryBalloon.MinimumMiB = *input.MemoryBalloonMinimumMiB
		if machine.MemoryBalloon.MinimumMiB == 0 {
			machine.MemoryBalloon = compute.MemoryBalloon{}
		} else if target := machine.MemoryBalloon.TargetMiB; target != 0 && target < machine.MemoryBalloon.MinimumMiB {
			machine.MemoryBalloon.TargetMiB = machine.MemoryBalloon.MinimumMiB
		}
	}
	if machine.MemoryBalloon.TargetMiB > machine.MemoryMiB {
		machine.MemoryBalloon.TargetMiB = 0
	}
	if input.CPUTopology != nil {
		machine.CPUTopology = *input.CPUTopology
	}
	if input.CPUPolicy != nil {
		machine.CPUPolicy = *input.CPUPolicy
	}
	if input.NICModel != nil {
		machine.NICModel = *input.NICModel
	}
	if input.StartPolicy != nil {
		machine.StartPolicy.Autostart = input.StartPolicy.Autostart
		machine.StartPolicy.DelaySeconds = input.StartPolicy.DelaySeconds
		if input.StartPolicy.Dependencies != nil {
			machine.StartPolicy.Dependencies = *input.StartPolicy.Dependencies
		}
	}
	machine.NetworkVLAN, machine.NetworkGeneration = input.NetworkVLAN, input.NetworkGeneration
	if input.GuestAgentEnabled != nil {
		machine.GuestAgentEnabled = *input.GuestAgentEnabled
	}
	if input.NestedVirtualization != nil {
		machine.NestedVirtualization = *input.NestedVirtualization
	}
	if input.BootOrder != nil {
		machine.BootOrder = *input.BootOrder
	}
	if input.Protection != nil {
		machine.Protection = *input.Protection
	}
	return machine
}

type VMEditInput struct {
	OperationID string `json:"operationId"`
	VMEdit
}

func (input VMEditInput) Valid(id string) bool {
	policy := input.StoragePolicy
	return ValidID(input.OperationID) && input.VMEdit.Valid(id) &&
		(policy == nil || policy.ID == "" || policy.Placement != nil)
}

type VMEditResult struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

func (l Linux) EditVM(ctx context.Context, id string, input VMEditInput) (VMEditResult, error) {
	if !input.Valid(id) {
		return VMEditResult{}, VMError{"invalid_vm_edit"}
	}
	if runtime.GOOS != "linux" {
		return VMEditResult{}, VMError{"compute_unavailable"}
	}
	check := func(ctx context.Context, next compute.Definition) error {
		if input.NetworkHotplug != nil {
			if *input.NetworkHotplug && !network.Available(ctx) {
				return VMError{Code: "vm_network_unavailable"}
			}
			return nil
		}
		if input.MemoryTargetMiB != nil {
			err := compute.ApplyVMMemoryTarget(ctx, next)
			switch {
			case errors.Is(err, compute.ErrMemoryBalloonPending):
				return VMError{Code: "vm_memory_target_pending"}
			case errors.Is(err, compute.ErrMemoryBalloonUnavailable):
				return VMError{Code: "vm_memory_target_unconfirmed"}
			default:
				return err
			}
		}
		if input.AdditionalNetworkAdapters != nil || input.NetworkAdapterSlot != 0 {
			if input.GuestPolicy != nil && !network.GuestPolicyAvailable(ctx) {
				return VMError{"vm_guest_policy_unavailable"}
			}
			return checkVMAdditionalAdapters(ctx, next.AdditionalNetworkAdapters)
		}
		if input.NestedVirtualization != nil && next.NestedVirtualization {
			if code := compute.VMSupportedNestedVirtualization().ErrorCode(); code != "" {
				return VMError{Code: code}
			}
		}
		if input.NICModel != nil && !next.NICModel.Supported(ctx) {
			return VMError{"vm_nic_model_unavailable"}
		}
		if input.StartPolicy != nil && !compute.VMAutostartEnabled(ctx) {
			return VMError{"vm_start_policy_unavailable"}
		}
		if input.CPUPolicy != nil && !compute.CPUControllerAvailable() {
			return VMError{"vm_cpu_policy_unavailable"}
		}
		if input.StoragePolicy != nil && input.StoragePolicy.Placement != nil {
			err := storage.CheckVMVolumeStoragePolicy(ctx, next.ID, next.ZFSVolume, next.SystemDiskBytes(), next.StoragePolicy.Constraints)
			if err != nil {
				return vmStorageError(err)
			}
		}
		if input.GuestPolicy != nil && !network.GuestPolicyAvailable(ctx) {
			return VMError{"vm_guest_policy_unavailable"}
		}
		if !input.networkOnly() {
			_, ram := hostMemory()
			if next.VCPUs > uint(runtime.NumCPU()) || (ram != nil && next.MemoryMiB > uint64(*ram)>>20) {
				return VMError{"vm_capacity"}
			}
		}
		if next.NetworkVLAN == 0 {
			if input.GuestPolicy != nil && next.GuestPolicy != (network.GuestPolicy{}) {
				return VMError{"vm_network_missing"}
			}
			return nil
		}
		group, err := network.Group(network.GroupsDir, next.NetworkVLAN)
		if err != nil {
			return VMError{"vm_network_missing"}
		}
		if input.networkOnly() && next.NetworkGeneration == "" {
			if err := network.CheckVMGroup(network.GroupsDir, next.NetworkVLAN, next.NetworkGeneration); err != nil {
				return VMError{"port_group_plan_changed"}
			}
		} else if next.NetworkGeneration != group.Generation {
			return VMError{"port_group_plan_changed"}
		}
		if !network.Available(ctx) {
			return VMError{"vm_network_unavailable"}
		}
		return nil
	}
	dir := compute.DefinitionsDir
	var result VMEditResult
	save := func() error {
		return compute.WithDefinitionLock(ctx, dir, true, func() error {
			var err error
			result, err = editVMDefinition(ctx, dir, id, input, compute.PowerState, check)
			return err
		})
	}
	var err error
	if input.NetworkVLAN != 0 || input.networkOnly() {
		err = network.WithGroupLock(ctx, network.GroupsDir, save)
	} else {
		err = save()
	}
	var rejection VMError
	if err != nil && !errors.As(err, &rejection) {
		slog.Error("VM configuration edit failed", "vm", id, "error", err)
	}
	return result, err
}

func checkVMAdditionalAdapters(ctx context.Context, configuration compute.VMAdditionalNetworkAdapters) error {
	adapters := configuration.Items()
	if slices.ContainsFunc(adapters, compute.VMNetworkAdapter.Connected) && !network.Available(ctx) {
		return VMError{"vm_network_unavailable"}
	}
	for _, adapter := range adapters {
		if adapter.Connected() {
			group, err := network.Group(network.GroupsDir, adapter.VLAN)
			if err != nil {
				return VMError{"vm_network_missing"}
			}
			if group.Generation != adapter.Generation {
				return VMError{"port_group_plan_changed"}
			}
		}
		if adapter.Model.Effective() != compute.NICVirtIO && !adapter.Model.Supported(ctx) {
			return VMError{"vm_nic_model_unavailable"}
		}
	}
	return nil
}

func editVMDefinition(ctx context.Context, dir, id string, input VMEditInput,
	stateOf func(context.Context, string) (string, error), check func(context.Context, compute.Definition) error,
) (VMEditResult, error) {
	if input.DataDiskTransfer != nil {
		return editVMDataDiskTransfer(ctx, dir, id, input, stateOf)
	}
	if input.DataDiskRemoval != nil {
		return editVMDataDiskRemoval(ctx, dir, id, input, stateOf)
	}
	if retired, err := compute.DefinitionRetired(dir, id); err != nil {
		return VMEditResult{}, err
	} else if retired {
		return VMEditResult{}, VMError{"vm_retired"}
	}
	existing, err := compute.Load(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return VMEditResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return VMEditResult{}, err
	}
	if input.MemoryTargetMiB != nil {
		return editLiveMemoryTarget(ctx, dir, existing, input, stateOf, check)
	}
	if input.LiveNetworkAdapter != nil {
		return editLiveNetworkAdapter(ctx, dir, existing, input, compute.CheckLiveNetworkAdapter, compute.ApplyLiveNetworkAdapter)
	}
	if input.DataDiskController != nil {
		return editDataDiskController(ctx, dir, existing, input, stateOf)
	}
	if input.DataDiskGiB != nil {
		return editVMDataDisk(ctx, existing, input, stateOf, compute.AttachVMDataDisk)
	}
	if input.DataDiskConnection != nil {
		return editVMDataDiskConnection(ctx, dir, existing, input, stateOf)
	}
	if input.LiveVCPUs != nil {
		return editLiveCPUs(ctx, dir, existing, input, compute.CheckLiveCPUHotplug, compute.ApplyLiveCPUHotplug)
	}
	if input.LiveMemoryMiB != nil {
		return editLiveMemory(ctx, dir, existing, input, compute.CheckLiveMemoryHotplug, compute.ApplyLiveMemoryHotplug, compute.CommitLiveMemoryEdit)
	}
	if input.MemoryHotplugCapacityMiB != nil {
		return editMemoryHotplugCapacity(ctx, dir, existing, input, stateOf)
	}
	if input.CPUHotplugCapacity != nil {
		return editCPUHotplugCapacity(ctx, dir, existing, input, stateOf)
	}
	if input.ExpectedCPUHotplugCapacity != nil && *input.ExpectedCPUHotplugCapacity != existing.CPUHotplugCapacity {
		return VMEditResult{}, VMError{Code: "vm_revision_changed"}
	}
	next := input.apply(existing)
	if input.NetworkAdapterSlot != 0 {
		adapters := existing.AdditionalNetworkAdapters.Items()
		index := slices.IndexFunc(adapters, func(adapter compute.VMNetworkAdapter) bool {
			return adapter.Slot == input.NetworkAdapterSlot
		})
		if index < 0 {
			return VMEditResult{}, VMError{"vm_network_adapter_missing"}
		}
		if input.NetworkEgressKBps != nil {
			adapters[index].EgressKBps = *input.NetworkEgressKBps
		}
		if input.GuestPolicy != nil {
			adapters[index].Policy = *input.GuestPolicy
		}
		config, err := compute.NewVMAdditionalNetworkAdapters(adapters)
		if err != nil {
			return VMEditResult{}, VMError{"invalid_vm_edit"}
		}
		next.SetAdditionalNetworkAdapters(config)
	}
	if input.AdditionalNetworkAdapters != nil {
		adapters := input.AdditionalNetworkAdapters.Items()
		existingBySlot := make(map[uint8]compute.VMNetworkAdapter)
		for _, adapter := range existing.AdditionalNetworkAdapters.Items() {
			existingBySlot[adapter.Slot] = adapter
		}
		for index := range adapters {
			current := existingBySlot[adapters[index].Slot]
			adapters[index].Policy = current.Policy
			adapters[index].EgressKBps = current.EgressKBps
		}
		config, err := compute.NewVMAdditionalNetworkAdapters(adapters)
		if err != nil {
			return VMEditResult{}, VMError{"invalid_vm_edit"}
		}
		next.SetAdditionalNetworkAdapters(config)
	}
	if change := input.StoragePolicy; change != nil {
		if !existing.ZFSVolume.Valid() {
			return VMEditResult{}, VMError{storage.VMStoragePoolUnavailable}
		}
		next.StoragePolicy = compute.StoragePolicyAssignment{}
		if change.ID != "" {
			if change.Placement == nil || change.Placement.PoolGUID != existing.ZFSVolume.PoolGUID {
				return VMEditResult{}, VMError{storage.VMStoragePolicyMismatch}
			}
			next.StoragePolicy = change.Placement.Policy
		}
	}
	if existing.LastEditID == input.OperationID {
		if next != existing {
			return VMEditResult{}, VMError{"vm_edit_conflict"}
		}
		return VMEditResult{ID: id, Revision: existing.Revision()}, compute.SyncDefinitions(dir)
	}
	if existing.Revision() != input.Revision {
		return VMEditResult{}, VMError{"vm_revision_changed"}
	}
	if err := ensureVMStorageMoveIdle(dir, id); err != nil {
		return VMEditResult{}, err
	}
	if !next.ValidCPUTopology() {
		return VMEditResult{}, VMError{"invalid_vm_cpu_topology"}
	}
	if !next.CPUPolicy.Valid(next.VCPUs) {
		return VMEditResult{}, VMError{"invalid_vm_cpu_policy"}
	}
	if !next.MemoryBalloon.Valid(next.MemoryMiB) {
		return VMEditResult{}, VMError{"vm_memory_balloon_range"}
	}
	if !next.MemoryHotplug.Valid(next.MemoryMiB) {
		return VMEditResult{}, VMError{"vm_memory_hotplug_capacity"}
	}
	if next.Validate() != nil {
		return VMEditResult{}, VMError{"invalid_vm_edit"}
	}
	if next.StartPolicy.Dependencies != "" && next.StartPolicy.Dependencies != existing.StartPolicy.Dependencies {
		_, err := compute.VMDependencyOrder([]string{next.ID}, func(id string) (compute.VMStartPolicy, error) {
			if id == next.ID {
				return next.StartPolicy, nil
			}
			retired, err := compute.DefinitionRetired(dir, id)
			if err != nil || retired {
				return compute.VMStartPolicy{}, errors.Join(err, compute.ErrVMRetired)
			}
			dependency, err := compute.Load(dir, id)
			return dependency.StartPolicy, err
		})
		if errors.Is(err, compute.ErrVMDependencyCycle) {
			return VMEditResult{}, VMError{"vm_start_dependency_cycle"}
		}
		if err != nil {
			return VMEditResult{}, VMError{"vm_start_dependency_unavailable"}
		}
	}
	withoutProtection := next
	withoutProtection.Protection = existing.Protection
	if withoutProtection != existing || next.Protection == existing.Protection {
		if err := check(ctx, next); err != nil {
			return VMEditResult{}, err
		}
		state, err := stateOf(ctx, id)
		if err != nil {
			return VMEditResult{}, err
		}
		if state != "stopped" && state != "failed" {
			return VMEditResult{}, VMError{"vm_edit_active"}
		}
	}
	next.LastEditID = input.OperationID
	if err := compute.CommitEdit(dir, next); err != nil {
		return VMEditResult{}, err
	}
	return VMEditResult{ID: id, Revision: next.Revision()}, nil
}

// Persist the requested target before asking QEMU. An interrupted or unconfirmed
// request can be retried, and a VM restart uses the same durable target.
func editLiveMemoryTarget(ctx context.Context, dir string, vm compute.Definition, input VMEditInput,
	stateOf func(context.Context, string) (string, error), apply func(context.Context, compute.Definition) error,
) (VMEditResult, error) {
	target := *input.MemoryTargetMiB
	replay := vm.LastEditID == input.OperationID
	if replay && vm.MemoryBalloon.Target(vm.MemoryMiB) != target {
		return VMEditResult{}, VMError{"vm_edit_conflict"}
	}
	if !replay && vm.Revision() != input.Revision {
		return VMEditResult{}, VMError{"vm_revision_changed"}
	}
	if vm.MemoryBalloon.MinimumMiB == 0 || vm.UbuntuAutoinstall && vm.FinishedInstallation == (compute.ISOAttachment{}) {
		return VMEditResult{}, VMError{"vm_memory_balloon_unavailable"}
	}
	if !vm.MemoryBalloon.Accepts(target, vm.MemoryMiB) {
		return VMEditResult{}, VMError{"vm_memory_balloon_range"}
	}
	if err := ensureVMStorageMoveIdle(dir, vm.ID); err != nil {
		return VMEditResult{}, err
	}
	if state, err := stateOf(ctx, vm.ID); err != nil || state != "running" {
		return VMEditResult{}, VMError{"vm_memory_target_inactive"}
	}
	if replay {
		if err := compute.SyncDefinitions(dir); err != nil {
			return VMEditResult{}, err
		}
	} else {
		vm.MemoryBalloon.TargetMiB = target
		if target == vm.MemoryMiB {
			vm.MemoryBalloon.TargetMiB = 0
		}
		vm.LastEditID = input.OperationID
		if err := compute.CommitEdit(dir, vm); err != nil {
			return VMEditResult{}, err
		}
	}
	if err := apply(ctx, vm); err != nil {
		return VMEditResult{}, err
	}
	return VMEditResult{ID: vm.ID, Revision: vm.Revision()}, nil
}

func (c *Client) EditVM(ctx context.Context, agentID, id string, input VMEditInput) (VMEditResult, error) {
	if !ValidID(agentID) || !input.Valid(id) {
		return VMEditResult{}, VMError{"invalid_vm_edit"}
	}
	var result VMEditResult
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/configuration", input, &result)
	if err == nil && (result.ID != id || !compute.ValidMediaDigest(result.Revision)) {
		return VMEditResult{}, ErrProtocol
	}
	return result, err
}
