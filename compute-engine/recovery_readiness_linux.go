//go:build linux

package compute

import (
	"context"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func VerifyRecoveredVM(ctx context.Context, vmID string) (cluster.RecoveryVMEvidence, error) {
	return verifyRecoveredVM(ctx, vmID, "", "")
}

func VerifyRecoveredVMForAgent(ctx context.Context, vmID, clusterID, nodeID string) (cluster.RecoveryVMEvidence, error) {
	if !ValidID(clusterID) || !ValidID(nodeID) {
		return cluster.RecoveryVMEvidence{}, cluster.ErrQuorumRecoveryVerification
	}
	return verifyRecoveredVM(ctx, vmID, clusterID, nodeID)
}

func verifyRecoveredVM(ctx context.Context, vmID, expectedCluster, expectedNode string) (cluster.RecoveryVMEvidence, error) {
	if os.Geteuid() != 0 || !ValidID(vmID) {
		return cluster.RecoveryVMEvidence{}, cluster.ErrQuorumRecoveryVerification
	}
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.RecoveryVMEvidence{}, err
	}
	if expectedNode != "" && expectedNode != node.NodeID {
		return cluster.RecoveryVMEvidence{}, cluster.ErrQuorumRecoveryVerification
	}
	var receipt cluster.RecoveryVMEvidence
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		vm, err := Load(DefinitionsDir, vmID)
		if err != nil {
			return err
		}
		if !vm.Clustered() || vm.Ownership.Owner != node || expectedCluster != "" && vm.Ownership.VM.ClusterID != expectedCluster {
			return cluster.ErrQuorumRecoveryVerification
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
		if err := vm.CheckNetworkGroups(network.GroupsDir); err != nil {
			return err
		}
		layout, err := InspectVMState("/var/lib", vm.ID)
		if err != nil {
			return err
		}
		reader, disk, err := openRecoveredVMVerificationDisk(ctx, vm, layout)
		if err != nil {
			return err
		}
		defer reader.Close()
		receipt, err = cluster.VerifyRecoveredHostVM(ctx, node, cluster.RecoveryVMVerification{
			Writer: vm.Ownership, Disk: disk, DefinitionRevision: vm.Revision(),
		})
		return err
	})
	return receipt, err
}

func ReadLocalRecoveryReadiness(ctx context.Context, clusterID string) (cluster.RecoveryReadiness, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.RecoveryReadiness{}, err
	}
	return cluster.ReadHostRecoveryReadiness(ctx, node, clusterID)
}

func FinalizeLocalRecovery(ctx context.Context, clusterID, operation, receipt string, apply bool) (cluster.RecoveryFinalization, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.RecoveryFinalization{}, err
	}
	return cluster.FinalizeHostQuorumRecovery(ctx, node, clusterID, operation, receipt, fencingDirectory, apply)
}

// Pin the original disk without a copy or a reservation that would interrupt
// QEMU. The lock protects the definition from a concurrent BBHyper edit.
func openRecoveredVMVerificationDisk(ctx context.Context, vm Definition, layout ManagedVMState) (*os.File, cluster.RecoveryDisk, error) {
	if vm.ZFSVolume.Valid() {
		if layout.Disk {
			return nil, cluster.RecoveryDisk{}, ErrVMStateLayout
		}
		volume, err := archivedRecoveryVolume(ctx, vm)
		if err != nil {
			return nil, cluster.RecoveryDisk{}, err
		}
		if volume.ReadOnly {
			return nil, cluster.RecoveryDisk{}, fmt.Errorf("%w: the original volume is read-only", cluster.ErrRecoveryDiskUnconfirmed)
		}
		file, err := storage.OpenVMVolumeForRead(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes())
		return file, cluster.RecoveryDisk{Volume: vm.ZFSVolume}, err
	}
	if !layout.Disk {
		return nil, cluster.RecoveryDisk{}, cluster.ErrRecoveryDiskUnconfirmed
	}
	if err := validateImportedDisk(layout.directoryPath, vm); err != nil {
		return nil, cluster.RecoveryDisk{}, err
	}
	file, _, err := openImportDisk(layout.diskPath)
	if err != nil {
		return nil, cluster.RecoveryDisk{}, err
	}
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(int(file.Fd()), &filesystem); err != nil {
		file.Close()
		return nil, cluster.RecoveryDisk{}, err
	}
	if filesystem.Flags&unix.ST_RDONLY != 0 {
		file.Close()
		return nil, cluster.RecoveryDisk{}, fmt.Errorf("%w: the original filesystem is read-only", cluster.ErrRecoveryDiskUnconfirmed)
	}
	identity, err := storage.LocalDiskIdentity(ctx, file)
	if err != nil {
		file.Close()
		return nil, cluster.RecoveryDisk{}, err
	}
	return file, cluster.RecoveryDisk{LocalDiskIdentity: identity}, nil
}
