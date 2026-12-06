//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

// ActivateTransferredVM adopts a staged source definition only after quorum
// confirms fencing for this boot. The normal systemd startup checks ownership
// again and the disk broker opens the exact volume for QEMU.
func ActivateTransferredVM(ctx context.Context, input FailoverActivation) (FailoverActivationResult, error) {
	if os.Geteuid() != 0 || !input.Valid() {
		return FailoverActivationResult{}, ErrFailoverDefinition
	}
	node, err := localOwnershipNode()
	if err != nil {
		return FailoverActivationResult{}, err
	}
	var result FailoverActivationResult
	err = WithDefinitionLock(ctx, ownershipDirectory, true, func() error {
		var err error
		result, err = activateTransferredVM(ctx, node, input)
		return err
	})
	return result, err
}

func activateTransferredVM(ctx context.Context, node cluster.NodeBoot, input FailoverActivation) (FailoverActivationResult, error) {
	var adopted Definition
	var requiredUplinks uint16
	id := input.VM.ID
	err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		ownership, err := cluster.ReadHostHandoffState(ctx, ownershipDirectory, input.VM, node, input.HandoffID)
		if err != nil {
			return err
		}
		if ownership.HAStartConfirmed {
			if current.Ownership != ownership.Claim {
				return ErrFailoverDefinition
			}
			adopted = current
			return nil
		}
		move := ownership.Fenced.Handoff
		var plan *cluster.HAPlan
		if move.HAApproval != "" {
			policy, err := cluster.ReadHostHAProtection(ctx, input.VM)
			if err != nil {
				return err
			}
			plan = policy.Plan
			if plan == nil || policy.OperationID != move.HAApproval || plan.Source != move.Previous {
				return cluster.ErrHAProtectionConflict
			}
			if plan.DefinitionRevision != input.PreviousRevision {
				return ErrFailoverDefinition
			}
			requiredUplinks = plan.GuestUplinkSlots
		}
		adopted, err = failoverDefinition(current, move, ownership.Claim, input.PreviousRevision)
		if errors.Is(err, ErrFailoverDefinition) && plan != nil && plan.Staging != nil {
			staged, rebaseErr := rebaseHAStagedDefinition(current, *plan)
			if rebaseErr != nil {
				return rebaseErr
			}
			adopted, err = failoverDefinition(staged, move, ownership.Claim, input.PreviousRevision)
		}
		if err != nil {
			return err
		}
		if err := verifyFailoverDestination(ctx, adopted); err != nil {
			return err
		}
		if _, err := checkVMGuestUplinks(ctx, adopted, requiredUplinks); err != nil {
			return err
		}
		if current.Ownership == adopted.Ownership {
			return SyncDefinitions(DefinitionsDir)
		}
		state, err := PowerState(ctx, id)
		if err != nil || (state != "stopped" && state != "failed") {
			return ErrPowerState
		}
		return CommitEdit(DefinitionsDir, adopted)
	})
	if err != nil {
		return FailoverActivationResult{}, err
	}

	var state string
	revision := adopted.Revision()
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		current, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if current.Revision() != revision {
			return ErrFailoverDefinition
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
			return err
		}
		ownership, err := cluster.ReadHostHandoffState(ctx, ownershipDirectory, input.VM, node, input.HandoffID)
		if err != nil {
			return err
		}
		if current.Ownership != ownership.Claim {
			return ErrFailoverDefinition
		}
		if ownership.HAStartConfirmed {
			state, err = PowerState(ctx, id)
			return err
		}
		if _, err := checkLiveMigrationGuestNetwork(ctx, current, requiredUplinks); err != nil {
			return err
		}
		state, err = changePower(ctx, id, PowerStart)
		if err != nil {
			return err
		}
		move := ownership.Fenced.Handoff
		if move.HAApproval != "" {
			var guest *cluster.HAGuestCheckTarget
			if current.GuestAgentEnabled {
				invocation, _ := vmServiceInvocation(ctx, id)
				guest = &cluster.HAGuestCheckTarget{InvocationID: invocation}
			}
			return cluster.ConfirmHostHAStart(ctx, ownershipDirectory, move, guest)
		}
		return CheckVMOwnership(ctx, current)
	})
	if err != nil {
		return FailoverActivationResult{}, err
	}
	return FailoverActivationResult{HandoffID: input.HandoffID, Ownership: adopted.Ownership, Revision: revision, State: state}, nil
}

// ObserveLocalHAProtectionSource exports the current owner definition and its
// managed physical network requirements for an administrator's HA approval.
func ObserveLocalHAProtectionSource(ctx context.Context, id string) (HAProtectionSource, error) {
	if os.Geteuid() != 0 || !ValidID(id) {
		return HAProtectionSource{}, ErrFailoverDefinition
	}
	var source HAProtectionSource
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		vm, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if err := validateFailoverConfiguration(vm); err != nil {
			return err
		}
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		slots, err := checkLiveMigrationGuestNetwork(ctx, vm, 0)
		if err != nil {
			return err
		}
		source = HAProtectionSource{Definition: vm, GuestUplinkSlots: slots}
		return nil
	})
	return source, err
}

// RecoverApprovedVM checks the staged definition before the destination
// attempts isolation. The writable volume is opened only after fencing.
func RecoverApprovedVM(ctx context.Context, input HAFailoverRecovery) (FailoverActivationResult, error) {
	if os.Geteuid() != 0 || !input.Valid() {
		return FailoverActivationResult{}, ErrFailoverDefinition
	}
	node, err := localOwnershipNode()
	if err != nil {
		return FailoverActivationResult{}, err
	}
	policy, err := cluster.ReadHostHAProtection(ctx, input.VM)
	if err != nil {
		return FailoverActivationResult{}, err
	}
	plan := policy.Plan
	if policy.OperationID != input.ApprovalID || plan == nil || (input.automatic && !plan.Automatic) ||
		(input.expectedRevision != "" && plan.DefinitionRevision != input.expectedRevision) || !slices.Contains(plan.Destinations, node.NodeID) {
		return FailoverActivationResult{}, cluster.ErrHAProtectionConflict
	}
	move := cluster.Handoff{ID: input.HandoffID, Previous: plan.Source, Destination: node,
		HAApproval: input.ApprovalID, HAPlacement: input.RequirePlacement, HAAutomatic: input.automatic}
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		staged, err := checkHAStaging(ctx, policy, move)
		if err != nil {
			return err
		}
		if move.HAPlacement && staged.Ownership == move.Previous {
			if err := checkHADestinationCapacity(staged); err != nil {
				return err
			}
		}
		_, err = cluster.TransferRedfishClaim(ctx, ownershipDirectory, fencingDirectory, move)
		return err
	})
	if err != nil {
		return FailoverActivationResult{}, err
	}
	return ActivateTransferredVM(ctx, FailoverActivation{VM: input.VM, HandoffID: input.HandoffID,
		PreviousRevision: plan.DefinitionRevision})
}

func ReportLocalHAReadiness(ctx context.Context, vm cluster.VM) (cluster.HAReadiness, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HAReadiness{}, err
	}
	policy, err := cluster.ReadHostHAProtection(ctx, vm)
	if err != nil {
		return cluster.HAReadiness{}, err
	}
	if policy.Plan == nil || !slices.Contains(policy.Plan.Destinations, node.NodeID) {
		return cluster.HAReadiness{}, cluster.ErrHAProtectionConflict
	}
	report := cluster.HAReadiness{VM: vm, Destination: node, ApprovalID: policy.OperationID,
		DefinitionRevision: policy.Plan.DefinitionRevision, GuestUplinkSlots: policy.Plan.GuestUplinkSlots}
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		staged, err := checkHAStaging(ctx, policy, cluster.Handoff{Previous: policy.Plan.Source, Destination: node})
		if err != nil {
			return err
		}
		if staged.Ownership != policy.Plan.Source {
			return ErrFailoverDefinition
		}
		if err := checkHADestinationCapacity(staged); err != nil {
			return err
		}
		return cluster.ReportHostHAReadiness(ctx, report)
	})
	if err != nil {
		return cluster.HAReadiness{}, err
	}
	return report, nil
}

func checkHAStaging(ctx context.Context, policy cluster.HAProtection, move cluster.Handoff) (Definition, error) {
	plan, vm := policy.Plan, policy.VM
	staged, err := Load(DefinitionsDir, vm.ID)
	if err != nil {
		return Definition{}, err
	}
	staged, err = rebaseHAStagedDefinition(staged, *plan)
	if err != nil {
		return Definition{}, err
	}
	if staged.ZFSVolume != plan.Volume || staged.SystemDiskBytes() != plan.DiskBytes {
		return Definition{}, ErrFailoverStorage
	}
	next := cluster.Claim{VM: vm, Owner: move.Destination, Generation: plan.Source.Generation + 1}
	if _, err := failoverDefinition(staged, move, next, plan.DefinitionRevision); err != nil {
		return Definition{}, err
	}
	if err := verifyFailoverHostLayout(staged); err != nil {
		return Definition{}, err
	}
	if _, err := checkVMGuestUplinks(ctx, staged, plan.GuestUplinkSlots); err != nil {
		return Definition{}, err
	}
	if staged.GuestAgentEnabled {
		if err := cluster.CheckHostHAGuestCheckAccess(ctx, ownershipDirectory, vm.ClusterID, move.Destination.NodeID); err != nil {
			return Definition{}, err
		}
	}
	if staged.Ownership == move.Previous {
		state, err := PowerState(ctx, staged.ID)
		if err != nil || (state != "stopped" && state != "failed") {
			return Definition{}, ErrPowerState
		}
	}
	volume, err := storage.ReadVMVolume(ctx, staged.ID, plan.Volume)
	if err != nil || volume.ReadOnly || volume.SizeBytes != plan.DiskBytes {
		return Definition{}, fmt.Errorf("verify OpenZFS volume before fencing: %w", errors.Join(ErrFailoverStorage, err))
	}
	return staged, nil
}

func checkHADestinationCapacity(vm Definition) error {
	for _, path := range []string{QEMU, "/etc/systemd/system/bbhyper-vm@.service", "/etc/systemd/system/bbhyper-vm-disk.socket"} {
		if err := runtimeFile(path); err != nil {
			return fmt.Errorf("verify HA destination runtime: %w", err)
		}
	}
	used, total := hostos.ReadMemory()
	if vm.VCPUs > uint(runtime.NumCPU()) || used == nil || total == nil || uint64(*total-*used)>>20 < vm.MemoryMiB {
		return errors.New("the HA destination cannot confirm enough CPU and available memory for this guest")
	}
	return nil
}

func EnableLocalHAActivation(ctx context.Context) error {
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	return cluster.EnableHostHAActivation(ctx, node.NodeID)
}

// ResumeHAActivations completes VM starts from quorum-confirmed handoffs
// for this boot. The worker never initiates fencing or changes disk ownership.
func ResumeHAActivations(ctx context.Context) ([]FailoverActivationResult, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return nil, err
	}
	snapshot, err := cluster.ObserveLocalHAOutages(ctx, node.NodeID)
	if err != nil {
		return nil, err
	}
	return resumeHAActivations(ctx, node, snapshot.PendingActivations, false)
}

func resumeHAActivations(ctx context.Context, node cluster.NodeBoot, pending []cluster.HAPendingActivation,
	automaticOnly bool,
) ([]FailoverActivationResult, error) {
	results := make([]FailoverActivationResult, 0)
	var failures []error
	for _, activation := range pending {
		if !activation.DestinationPresent || activation.Handoff.Destination != node ||
			(automaticOnly && !activation.Handoff.HAAutomatic) {
			continue
		}
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		move := activation.Handoff
		attempt, cancel := context.WithTimeout(ctx, 40*time.Second)
		result, err := ActivateTransferredVM(attempt, FailoverActivation{
			VM: move.Previous.VM, HandoffID: move.ID, PreviousRevision: activation.DefinitionRevision,
		})
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("activate HA VM %s: %w", move.Previous.VM.ID, err))
			continue
		}
		results = append(results, result)
	}
	return results, errors.Join(failures...)
}

func verifyFailoverDestination(ctx context.Context, vm Definition) error {
	if err := verifyFailoverHostLayout(vm); err != nil {
		return err
	}
	device, err := storage.OpenVMVolumeDevice(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFailoverStorage, err)
	}
	return device.Close()
}

func verifyFailoverHostLayout(vm Definition) error {
	if err := vm.checkNestedVirtualization(); err != nil {
		return err
	}
	retired, err := DefinitionRetired(DefinitionsDir, vm.ID)
	if err != nil {
		return err
	}
	if retired {
		return ErrVMRetired
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm.ID); err != nil {
		return err
	}
	state, err := InspectVMState("/var/lib", vm.ID)
	if err != nil || state.Disk {
		return errors.Join(ErrVMStateLayout, err)
	}
	if err := vm.CheckNetworkGroups(network.GroupsDir); err != nil {
		return fmt.Errorf("%w: %w", ErrFailoverNetwork, err)
	}
	return nil
}
