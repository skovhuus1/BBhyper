//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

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
	var adopted Definition
	id := input.VM.ID
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		move, claim, err := cluster.ReadCompletedHostHandoff(ctx, ownershipDirectory, input.VM, node, input.HandoffID)
		if err != nil {
			return err
		}
		adopted, err = failoverDefinition(current, move, claim, input.PreviousRevision)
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
		if err := CheckVMOwnership(ctx, current); err != nil {
			return err
		}
		state, err = changePower(ctx, id, PowerStart)
		if err != nil {
			return err
		}
		return CheckVMOwnership(ctx, current)
	})
	if err != nil {
		return FailoverActivationResult{}, err
	}
	return FailoverActivationResult{HandoffID: input.HandoffID, Ownership: adopted.Ownership, Revision: revision, State: state}, nil
}

func verifyFailoverDestination(ctx context.Context, vm Definition) error {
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
		if vm.NetworkGeneration == "" {
			return network.ErrGroupChanged
		}
		if err := network.CheckVMGroup(network.GroupsDir, vm.NetworkVLAN, vm.NetworkGeneration); err != nil {
			return err
		}
	}
	device, err := storage.OpenVMVolumeDevice(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFailoverStorage, err)
	}
	return device.Close()
}
