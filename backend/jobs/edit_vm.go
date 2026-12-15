package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/storage-engine"
)

const EditVM = "vm.edit"
const NetworkRatePermission = "network.portgroups.manage"

var ErrNetworkRatePermission = errors.New("the actor cannot manage VM networks")
var ErrDataDiskPermission = errors.New("the actor cannot allocate VM disk capacity")
var ErrDataDiskTransferPermission = errors.New("the actor cannot transfer VM disks")

type VMEditRequest struct {
	VMID string `json:"vmId"`
	agent.VMEdit
}

func (s *Service) SubmitEditVM(ctx context.Context, actor auth.User, hostID, id string, input VMEditRequest) (Job, error) {
	if (input.NetworkEgressKBps != nil || input.GuestPolicy != nil) && !actor.Can(NetworkRatePermission) {
		return Job{}, ErrNetworkRatePermission
	}
	if (input.DataDiskGiB != nil || input.DataDiskConnection != nil) && !actor.Can(ResizeVMDiskPermission) {
		return Job{}, ErrDataDiskPermission
	}
	if input.DataDiskTransfer != nil && (!actor.Can("vms.edit") || !actor.Can(MoveVMStoragePermission)) {
		return Job{}, ErrDataDiskTransferPermission
	}
	if input.DataDiskRemoval != nil && (!actor.Can("vms.edit") || !actor.Can(DeleteDiskPermission)) {
		return Job{}, ErrDeleteDiskPermission
	}
	input.Name = strings.TrimSpace(input.Name)
	if !agent.ValidID(id) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid(input.VMID) ||
		(input.StoragePolicy != nil && input.StoragePolicy.Placement != nil) {
		return Job{}, ErrInvalid
	}
	if input.DataDiskRemoval != nil {
		return s.submitVMChange(ctx, actor, hostID, id, input.VMID, EditVM, "vmDataDiskRemoval", input)
	}
	vmSettings := input.BootOrder != nil || input.Protection != nil || input.NetworkEgressKBps != nil ||
		input.GuestPolicy != nil || input.CPUTopology != nil || input.CPUPolicy != nil || input.NICModel != nil || input.StartPolicy != nil
	memoryChange := input.MemoryTargetMiB != nil || input.MemoryBalloonMinimumMiB != nil
	additionalAdapters := input.AdditionalNetworkAdapters != nil || input.NetworkAdapterSlot != 0
	newNetworkHotplug := input.LiveNetworkAdapter != nil || input.NetworkHotplug != nil && *input.NetworkHotplug
	newCPUHotplug := input.LiveVCPUs != nil || input.CPUHotplugCapacity != nil && *input.CPUHotplugCapacity != 0
	newMemoryHotplug := input.LiveMemoryMiB != nil || input.MemoryHotplugCapacityMiB != nil && *input.MemoryHotplugCapacityMiB != 0
	if transfer := input.DataDiskTransfer; transfer != nil {
		return s.submitPreparedVMChange(ctx, actor, hostID, id, input.VMID, EditVM, "vmDataDiskTransfer", &input,
			func(tx pgx.Tx, host string, prior json.RawMessage) error {
				if prior != nil {
					return nil
				}
				var sourcePresent bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_resources
					WHERE host_id=$1 AND present AND kind='vm' AND external_id=$2)`,
					host, transfer.SourceVMID).Scan(&sourcePresent); err != nil {
					return err
				}
				if !sourcePresent {
					return ErrNotFound
				}
				return nil
			})
	}
	newDataDisk := input.DataDiskGiB != nil || input.DataDiskController != nil || input.DataDiskConnection != nil
	if input.StoragePolicy == nil && input.GuestAgentEnabled == nil && input.NestedVirtualization == nil && !vmSettings && !memoryChange &&
		!additionalAdapters && !newNetworkHotplug && !newCPUHotplug && !newMemoryHotplug && !newDataDisk {
		return s.submitVMChange(ctx, actor, hostID, id, input.VMID, EditVM, "vmEdit", input)
	}
	if input.StoragePolicy != nil {
		change := *input.StoragePolicy
		input.StoragePolicy = &change
	}
	return s.submitPreparedVMChange(ctx, actor, hostID, id, input.VMID, EditVM, "vmEdit", &input,
		func(tx pgx.Tx, host string, prior json.RawMessage) error {
			if prior == nil && (newCPUHotplug || newMemoryHotplug || newDataDisk) {
				var cpuSupported, memorySupported, dataDiskSupported, diskConnectionSupported bool
				if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmCpuHotplug":true}'::jsonb,
					capabilities @> '{"vmMemoryHotplug":true}'::jsonb, capabilities @> '{"vmDataDisks":true}'::jsonb,
					capabilities @> '{"vmDataDiskConnection":true}'::jsonb
					FROM host_connections WHERE id=$1`, host).Scan(&cpuSupported, &memorySupported, &dataDiskSupported, &diskConnectionSupported); err != nil {
					return err
				}
				if newCPUHotplug && !cpuSupported || newMemoryHotplug && !memorySupported || newDataDisk && !dataDiskSupported ||
					input.DataDiskConnection != nil && !diskConnectionSupported {
					return ErrPowerUnavailable
				}
			}
			if prior == nil && input.DataDiskStorageID != "" {
				var supported bool
				if err := tx.QueryRow(ctx, `SELECT capabilities @> jsonb_build_object(
					'vmDataStores',jsonb_build_array(jsonb_build_object('id',$2::text)))
					FROM host_connections WHERE id=$1`, host, input.DataDiskStorageID).Scan(&supported); err != nil {
					return err
				}
				if !supported {
					return agent.VMError{Code: "vm_data_disk_storage_unavailable"}
				}
			}
			if prior == nil && newNetworkHotplug {
				var supported bool
				if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmNetworkHotplug":true}'::jsonb
					FROM host_connections WHERE id=$1`, host).Scan(&supported); err != nil {
					return err
				}
				if !supported {
					return ErrPowerUnavailable
				}
			}
			if prior == nil && additionalAdapters {
				var supported bool
				if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmMultipleNetworkAdapters":true}'::jsonb
					FROM host_connections WHERE id=$1`, host).Scan(&supported); err != nil {
					return err
				}
				if !supported {
					return ErrPowerUnavailable
				}
			}
			if prior == nil && vmSettings {
				var bootOrder, protection, networkRate, guestPolicy, priority, topology, cpuPolicy, nicModel, startPolicy, startDependencies bool
				var requestedModel string
				if input.NICModel != nil {
					requestedModel = string(input.NICModel.Effective())
				}
				if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmBootOrder":true}'::jsonb,
					capabilities @> '{"vmProtection":true}'::jsonb, capabilities @> '{"vmNetworkRate":true}'::jsonb,
					capabilities @> '{"vmGuestPolicy":true}'::jsonb, capabilities @> '{"vmNetworkPriority":true}'::jsonb,
					capabilities @> '{"vmCpuTopology":true}'::jsonb,
					capabilities @> '{"vmCpuPolicy":true}'::jsonb, COALESCE((capabilities->'vmNicModels') ? $2, false),
					capabilities @> '{"vmStartPolicy":true}'::jsonb, capabilities @> '{"vmStartDependencies":true}'::jsonb
					FROM host_connections WHERE id=$1`, host, requestedModel).Scan(&bootOrder, &protection, &networkRate, &guestPolicy, &priority, &topology, &cpuPolicy, &nicModel, &startPolicy, &startDependencies); err != nil {
					return err
				}
				if (input.BootOrder != nil && !bootOrder) || (input.Protection != nil && !protection) ||
					(input.NetworkEgressKBps != nil && !networkRate) || (input.GuestPolicy != nil && !guestPolicy) ||
					(input.GuestPolicy != nil && input.GuestPolicy.Priority != "" && !priority) ||
					(input.CPUTopology != nil && !topology) || (input.CPUPolicy != nil && !cpuPolicy) ||
					(input.NICModel != nil && !nicModel) || (input.StartPolicy != nil &&
					(!startPolicy || input.StartPolicy.Dependencies != nil && !startDependencies)) {
					return ErrPowerUnavailable
				}
			}
			if prior == nil && input.GuestAgentEnabled != nil {
				if err := requireVMGuestAgent(ctx, tx, host); err != nil {
					return err
				}
			}
			if prior == nil && input.NestedVirtualization != nil {
				if err := requireVMNestedVirtualization(ctx, tx, host, *input.NestedVirtualization); err != nil {
					return err
				}
			}
			if prior == nil && memoryChange {
				if err := requireVMMemoryBalloon(ctx, tx, host); err != nil {
					return err
				}
			}
			change := input.StoragePolicy
			if change == nil {
				return nil
			}
			if prior != nil {
				var saved VMEditRequest
				if err := json.Unmarshal(prior, &saved); err != nil {
					return err
				}
				if saved.StoragePolicy == nil || saved.StoragePolicy.ID != change.ID || saved.StoragePolicy.Revision != change.Revision {
					return ErrConflict
				}
				change.Placement = saved.StoragePolicy.Placement
				return nil
			}
			return bindVMStoragePolicyEdit(ctx, tx, actor.OrganizationID, host, input.VMID, change)
		})
}

func (s *Service) ResumeVMDataDiskTransfer(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can("vms.edit") || !actor.Can(MoveVMStoragePermission) {
		return ErrDataDiskTransferPermission
	}
	return s.resumeScopedDiskChange(ctx, actor, id, EditVM, "dataDiskTransfer")
}

func (s *Service) ResumeVMDataDiskRemoval(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can("vms.edit") || !actor.Can(DeleteDiskPermission) {
		return ErrDeleteDiskPermission
	}
	return s.resumeScopedDiskChange(ctx, actor, id, EditVM, "dataDiskRemoval")
}

func bindVMStoragePolicyEdit(ctx context.Context, tx pgx.Tx, organization, host, vm string, change *agent.VMStoragePolicyEdit) error {
	var poolGUID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(observed_state->>'systemDiskZfsPoolGuid','') FROM host_resources
		WHERE host_id=$1 AND kind='vm' AND external_id=$2 AND present`, host, vm).Scan(&poolGUID); err != nil {
		return err
	}
	if !storage.ValidZFSGUID(poolGUID) {
		return agent.VMError{Code: storage.VMStoragePoolUnavailable}
	}
	if change.ID == "" {
		return nil
	}
	policy, err := readVMStoragePolicy(ctx, tx, organization, change.ID, change.Revision)
	if err != nil {
		return err
	}
	pools, err := vmStoragePools(ctx, tx, host, false)
	if err != nil {
		return err
	}
	pool, code := policy.Requirements.SelectPool(pools, poolGUID, 0)
	if code != "" {
		return agent.VMError{Code: code}
	}
	change.Placement = policy.placement(pool.GUID)
	return nil
}

func (s *Service) runEditVM(ctx context.Context, job Job, input VMEditRequest) (agent.VMEditResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.editVM(work, job.OrganizationID, job.HostID, input.VMID,
		agent.VMEditInput{OperationID: job.ID, VMEdit: input.VMEdit})
}
