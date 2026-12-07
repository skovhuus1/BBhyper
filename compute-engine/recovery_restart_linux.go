//go:build linux

package compute

import (
	"context"
	"fmt"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type RecoveredVMRestart struct {
	Operation string                       `json:"operationId"`
	Phase     cluster.RecoveryRestartPhase `json:"phase"`
	Applied   bool                         `json:"applied"`
	Ownership cluster.Claim                `json:"ownership"`
}

func RestartRecoveredVM(ctx context.Context, vmID, operation, isolation string, phase cluster.RecoveryRestartPhase, apply bool) (RecoveredVMRestart, error) {
	if os.Geteuid() != 0 || !ValidID(vmID) || !ValidID(operation) {
		return RecoveredVMRestart{}, cluster.ErrRecoveryRestartUnconfirmed
	}
	node, err := localOwnershipNode()
	if err != nil {
		return RecoveredVMRestart{}, err
	}
	result := RecoveredVMRestart{Operation: operation, Phase: phase, Applied: apply}
	err = WithDefinitionLock(ctx, DefinitionsDir, apply, func() error {
		vm, err := Load(DefinitionsDir, vmID)
		if err != nil {
			return err
		}
		if !vm.Clustered() || vm.Ownership.Owner.NodeID != node.NodeID {
			return cluster.ErrRecoveryRestartUnconfirmed
		}
		if _, err := checkArchivedVMRegistration(ctx, DefinitionsDir, vm, true); err != nil {
			return err
		}
		layout, err := InspectVMState("/var/lib", vm.ID)
		if err != nil {
			return err
		}
		source, err := openStoppedVMSource(ctx, vm, layout, nil)
		if err != nil {
			return err
		}
		defer source.close()
		var localIdentity string
		if !vm.ZFSVolume.Valid() {
			localIdentity, err = storage.LocalDiskIdentity(ctx, source.disk.file)
			if err != nil {
				return err
			}
		}
		var disk ArchivedVMRegistration
		readOnly, err := describeArchivedDisk(ctx, vm, source.disk, localIdentity, &disk)
		if err != nil {
			return err
		}
		if apply && phase == cluster.RecoveryRestartResume {
			if readOnly {
				return fmt.Errorf("%w: mount or import the original VM storage read-write", cluster.ErrRecoveryRestartUnconfirmed)
			}
			if err := vm.CheckNetworkGroups(network.GroupsDir); err != nil {
				return err
			}
		}
		settings := vm
		settings.Ownership = cluster.Claim{}
		writer, err := cluster.RestartHostRecoveryWriter(ctx, phase, cluster.RecoveryRestartRequest{
			Expected: vm.Ownership, Node: node, Operation: operation, DefinitionSHA256: settings.Revision(),
			Disk:             cluster.RecoveryDisk{Volume: vm.ZFSVolume, LocalDiskIdentity: disk.LocalDiskIdentity},
			IsolationReceipt: isolation,
		}, fencingDirectory, apply)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrVMOwnership, err)
		}
		result.Ownership = writer.Claim
		if !apply || phase != cluster.RecoveryRestartResume {
			return nil
		}
		if vm.Ownership == writer.Claim {
			return SyncDefinitions(DefinitionsDir)
		}
		vm.Ownership = writer.Claim
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		return CommitEdit(DefinitionsDir, vm)
	})
	if err != nil {
		return RecoveredVMRestart{}, err
	}
	return result, nil
}
