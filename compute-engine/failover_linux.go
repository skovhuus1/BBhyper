//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"virtualization-platform/cluster-engine"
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
		adopted, err = failoverDefinition(current, ownership.Fenced.Handoff, ownership.Claim, input.PreviousRevision)
		if err != nil {
			return err
		}
		if err := verifyFailoverDestination(ctx, adopted); err != nil {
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
		state, err = changePower(ctx, id, PowerStart)
		if err != nil {
			return err
		}
		move := ownership.Fenced.Handoff
		if move.HAApproval != "" {
			return cluster.ConfirmHostHAStart(ctx, ownershipDirectory, move)
		}
		return CheckVMOwnership(ctx, current)
	})
	if err != nil {
		return FailoverActivationResult{}, err
	}
	return FailoverActivationResult{HandoffID: input.HandoffID, Ownership: adopted.Ownership, Revision: revision, State: state}, nil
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
	if policy.OperationID != input.ApprovalID || plan == nil || !slices.Contains(plan.Destinations, node.NodeID) {
		return FailoverActivationResult{}, cluster.ErrHAProtectionConflict
	}
	move := cluster.Handoff{ID: input.HandoffID, Previous: plan.Source, Destination: node, HAApproval: input.ApprovalID}
	next := cluster.Claim{VM: input.VM, Owner: node, Generation: plan.Source.Generation + 1}
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		staged, err := Load(DefinitionsDir, input.VM.ID)
		if err != nil {
			return err
		}
		if staged.ZFSVolume != plan.Volume || staged.SystemDiskBytes() != plan.DiskBytes {
			return ErrFailoverStorage
		}
		if _, err := failoverDefinition(staged, move, next, plan.DefinitionRevision); err != nil {
			return err
		}
		if err := verifyFailoverHostLayout(staged); err != nil {
			return err
		}
		if staged.Ownership == move.Previous {
			state, err := PowerState(ctx, staged.ID)
			if err != nil || (state != "stopped" && state != "failed") {
				return ErrPowerState
			}
		}
		volume, err := storage.ReadVMVolume(ctx, staged.ID, plan.Volume)
		if err != nil || volume.ReadOnly || volume.SizeBytes != plan.DiskBytes {
			return fmt.Errorf("verify OpenZFS volume before fencing: %w", errors.Join(ErrFailoverStorage, err))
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
	results := make([]FailoverActivationResult, 0)
	var failures []error
	for _, activation := range snapshot.PendingActivations {
		if !activation.DestinationPresent || activation.Handoff.Destination != node {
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
	if vm.NetworkVLAN != 0 {
		if err := network.CheckVMGroup(network.GroupsDir, vm.NetworkVLAN, vm.NetworkGeneration); err != nil {
			return err
		}
	}
	return nil
}
