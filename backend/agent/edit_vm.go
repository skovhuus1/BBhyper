package agent

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type VMEdit struct {
	Revision             string                `json:"revision"`
	Name                 string                `json:"name"`
	VCPUs                uint                  `json:"vcpus"`
	MemoryMiB            uint64                `json:"memoryMiB"`
	NetworkVLAN          uint16                `json:"networkVlan"`
	NetworkGeneration    string                `json:"networkGeneration,omitempty"`
	NetworkEgressKBps    *uint32               `json:"networkEgressKBps,omitempty"`
	NetworkRateOnly      bool                  `json:"networkRateOnly,omitempty"`
	NetworkPolicyOnly    bool                  `json:"networkPolicyOnly,omitempty"`
	GuestPolicy          *network.GuestPolicy  `json:"guestPolicy,omitempty"`
	CPUTopology          *compute.CPUTopology  `json:"cpuTopology,omitempty"`
	CPUPolicy            *compute.CPUPolicy    `json:"cpuPolicy,omitempty"`
	StartPolicy          *VMStartPolicyEdit    `json:"startPolicy,omitempty"`
	GuestAgentEnabled    *bool                 `json:"guestAgentEnabled,omitempty"`
	BootOrder            *compute.BootOrder    `json:"bootOrder,omitempty"`
	Protection           *compute.VMProtection `json:"protection,omitempty"`
	StoragePolicy        *VMStoragePolicyEdit  `json:"storagePolicy,omitempty"`
	NICModel             *compute.VMNICModel   `json:"nicModel,omitempty"`
	NestedVirtualization *bool                 `json:"nestedVirtualization,omitempty"`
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
	return input.NetworkRateOnly || input.NetworkPolicyOnly
}

func (input VMEdit) Valid(id string) bool {
	if input.networkOnly() {
		rateOnly := input.NetworkRateOnly && !input.NetworkPolicyOnly && input.GuestPolicy == nil &&
			input.NetworkEgressKBps != nil && *input.NetworkEgressKBps <= network.MaxGuestEgressKBps
		policyOnly := input.NetworkPolicyOnly && !input.NetworkRateOnly && input.NetworkEgressKBps == nil &&
			input.GuestPolicy != nil && input.GuestPolicy.Valid()
		return ValidID(id) && compute.ValidMediaDigest(input.Revision) && (rateOnly || policyOnly) &&
			input.Name == "" && input.VCPUs == 0 && input.MemoryMiB == 0 && input.NetworkVLAN == 0 &&
			input.NetworkGeneration == "" && input.GuestAgentEnabled == nil && input.BootOrder == nil &&
			input.Protection == nil && input.StoragePolicy == nil && input.CPUTopology == nil && input.CPUPolicy == nil && input.NICModel == nil &&
			input.StartPolicy == nil && input.NestedVirtualization == nil
	}
	if input.GuestPolicy != nil {
		return false
	}
	machine := input.apply(compute.Definition{ID: id, Version: compute.Version, DiskGiB: 1})
	return compute.ValidMediaDigest(input.Revision) && machine.Validate() == nil &&
		(input.StoragePolicy == nil || input.StoragePolicy.valid()) && (input.CPUPolicy == nil || input.CPUPolicy.Weight != 0)
}

func (input VMEdit) apply(machine compute.Definition) compute.Definition {
	if input.NetworkEgressKBps != nil {
		machine.NetworkEgressKBps = *input.NetworkEgressKBps
	}
	if input.GuestPolicy != nil {
		machine.SetGuestPolicy(*input.GuestPolicy)
	}
	if input.networkOnly() {
		return machine
	}
	machine.Name, machine.VCPUs, machine.MemoryMiB = strings.TrimSpace(input.Name), input.VCPUs, input.MemoryMiB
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
	return result, err
}

func editVMDefinition(ctx context.Context, dir, id string, input VMEditInput,
	stateOf func(context.Context, string) (string, error), check func(context.Context, compute.Definition) error,
) (VMEditResult, error) {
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
	next := input.apply(existing)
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
	if !next.CPUTopology.Valid(next.VCPUs) {
		return VMEditResult{}, VMError{"invalid_vm_cpu_topology"}
	}
	if !next.CPUPolicy.Valid(next.VCPUs) {
		return VMEditResult{}, VMError{"invalid_vm_cpu_policy"}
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
