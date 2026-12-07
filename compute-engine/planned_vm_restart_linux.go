//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

// InspectPlannedVMRestart only returns a plan for a stopped clustered VM whose
// previous writer was this node on the original boot of a witnessed restart.
func InspectPlannedVMRestart(ctx context.Context, id string, witness PlannedRestartWitness) (*cluster.PlannedVMRestart, error) {
	if os.Geteuid() != 0 || !ValidID(id) || witness == nil {
		return nil, ErrVMOwnership
	}
	var plan *cluster.PlannedVMRestart
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		definition, err := Load(DefinitionsDir, id)
		if err != nil || !definition.Clustered() {
			return err
		}
		node, err := localOwnershipNode()
		if err != nil || definition.Ownership.Owner == node {
			return err
		}
		if definition.Ownership.Owner.NodeID != node.NodeID {
			return ErrVMOwnership
		}
		operation, err := witness(definition.Ownership.Owner, node)
		if err != nil {
			return err
		}
		if err := verifyStoppedRestartVM(ctx, definition); err != nil {
			return err
		}
		plan = &cluster.PlannedVMRestart{Handoff: cluster.Handoff{ID: operation,
			Previous: definition.Ownership, Destination: node}, Revision: definition.Revision()}
		definition.Ownership = plan.Claim()
		plan.NextRevision = definition.Revision()
		if !plan.Valid() {
			return ErrVMOwnership
		}
		return nil
	})
	return plan, err
}

// AdoptPlannedVMRestart persists only the owner change authorized by quorum.
// The ordinary power action still checks ownership and admits the VM.
func AdoptPlannedVMRestart(ctx context.Context, plan cluster.PlannedVMRestart, witness PlannedRestartWitness) error {
	if os.Geteuid() != 0 || !plan.Valid() || witness == nil {
		return ErrVMOwnership
	}
	move := plan.Handoff
	node, err := localOwnershipNode()
	if err != nil || node != move.Destination {
		return errors.Join(ErrVMOwnership, err)
	}
	operation, err := witness(move.Previous.Owner, node)
	if err != nil {
		return err
	}
	if operation != move.ID {
		return ErrPlannedVMRestartWitness
	}
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, move.Previous.VM.ID)
		if err != nil {
			return err
		}
		adopted, err := adoptRestartDefinition(current, plan)
		if err != nil {
			return err
		}
		if err := cluster.ConfirmHostPlannedVMRestart(ctx, ownershipDirectory, node, plan); err != nil {
			return err
		}
		if current.Ownership == adopted.Ownership {
			return SyncDefinitions(DefinitionsDir)
		}
		if err := verifyStoppedRestartVM(ctx, current); err != nil {
			return err
		}
		return CommitEdit(DefinitionsDir, adopted)
	})
}

func verifyStoppedRestartVM(ctx context.Context, vm Definition) error {
	if err := checkUnreservedMigrationDestination(ctx, DefinitionsDir, vm.ID); err != nil {
		return err
	}
	if err := checkNoLiveMigrationDiskReservation(DefinitionsDir, vm.ID); err != nil {
		return err
	}
	if err := verifyFailoverHostLayout(vm); err != nil {
		return err
	}
	volume, err := storage.ReadVMVolume(ctx, vm.ID, vm.ZFSVolume)
	if err != nil || volume.ReadOnly || volume.SizeBytes != vm.SystemDiskBytes() {
		return errors.Join(ErrFailoverStorage, err)
	}
	return nil
}
