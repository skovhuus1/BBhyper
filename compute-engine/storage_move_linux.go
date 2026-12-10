//go:build linux

package compute

import (
	"context"
	"os"

	"virtualization-platform/storage-engine"
)

func MoveStoppedVMStorage(ctx context.Context, definitions, id string, input StorageMoveInput) (Definition, error) {
	if !input.Valid(id) {
		return Definition{}, ErrStorageMoveConflict
	}
	var before Definition
	var sourceDisk *os.File
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		var err error
		before, err = Load(definitions, id)
		if err != nil {
			return err
		}
		if before.StorageMove.OperationID == input.OperationID {
			if before.StorageMove.PreviousRevision != input.Revision ||
				before.StorageMove.Destination.PoolGUID != input.DestinationPoolGUID || before.StorageMove.SourceSealGUID != "" {
				return ErrStorageMoveConflict
			}
			return SyncDefinitions(definitions)
		}
		if err := verifyStoppedStorageMove(ctx, definitions, before, input); err != nil {
			return err
		}
		device, err := storage.OpenVMVolumeForRead(ctx, id, before.ZFSVolume, before.SystemDiskBytes())
		if err != nil {
			return err
		}
		if err := lockZFSSystemDisk(ctx, device); err != nil {
			device.Close()
			return err
		}
		sourceDisk = device
		return nil
	})
	if err != nil {
		return Definition{}, err
	}
	if sourceDisk == nil {
		return before, nil
	}
	defer sourceDisk.Close()

	// The disk remains locked while the stream copies. Other VMs can acquire
	// the definitions lock during a long transfer.
	replica, err := storage.CopyVMVolume(ctx, id, input.OperationID, before.ZFSVolume, input.DestinationPoolGUID,
		before.SystemDiskBytes(), input.Requirements)
	if err != nil {
		return Definition{}, err
	}
	var after Definition
	err = WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := Load(definitions, id)
		if err != nil {
			return err
		}
		if err := verifyStoppedStorageMove(ctx, definitions, current, input); err != nil {
			return err
		}
		if err := storage.CheckVMVolumeStoragePolicy(ctx, id, replica.Ref, current.SystemDiskBytes(), input.Requirements.VMStorageConstraints); err != nil {
			return err
		}
		receipt := StorageMoveReceipt{
			OperationID: input.OperationID, PreviousRevision: input.Revision,
			Source: current.ZFSVolume, Destination: replica.Ref, CheckpointGUID: replica.CheckpointGUID,
		}
		after, err = commitStorageMove(definitions, current, receipt)
		return err
	})
	return after, err
}

// The caller holds the exclusive definition lock and has verified the target
// volume. Keep the durable update identical for a stopped and a paused VM.
func commitStorageMove(definitions string, current Definition, receipt StorageMoveReceipt) (Definition, error) {
	if !receipt.valid(receipt.Destination) || !receipt.Destination.Valid() || receipt.SourceReleased ||
		current.ZFSVolume != receipt.Source || current.Revision() != receipt.PreviousRevision {
		return Definition{}, ErrStorageMoveConflict
	}
	current.StorageMove = receipt
	current.ZFSVolume = receipt.Destination
	if current.FileStorageMove.FileMove.DataDiskID == "" {
		current.FileStorageMove = StorageMoveReceipt{}
	}
	return current, CommitEdit(definitions, current)
}

func verifyStoppedStorageMove(ctx context.Context, definitions string, vm Definition, input StorageMoveInput) error {
	if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
		return err
	}
	if err := verifyStorageMoveDefinition(ctx, definitions, vm, input); err != nil {
		return err
	}
	state, err := PowerState(ctx, vm.ID)
	if err != nil {
		return err
	}
	if state != "stopped" && state != "failed" {
		return ErrStorageMoveActive
	}
	return nil
}

func verifyStorageMoveDefinition(ctx context.Context, definitions string, vm Definition, input StorageMoveInput) error {
	retired, err := DefinitionRetired(definitions, vm.ID)
	if err != nil {
		return err
	}
	if retired || vm.Revision() != input.Revision || vm.ZFSVolume.PoolGUID == input.DestinationPoolGUID {
		return ErrStorageMoveConflict
	}
	if !vm.ZFSVolume.Valid() {
		return ErrStorageMoveUnsupported
	}
	if vm.StorageMove.OperationID != "" && !vm.StorageMove.SourceReleased ||
		vm.FileStorageMove.OperationID != "" && !vm.FileStorageMove.SourceReleased {
		return ErrStorageMoveConflict
	}
	if vm.StoragePolicy.Valid() && vm.StoragePolicy.Constraints != input.Requirements.VMStorageConstraints {
		return ErrStorageMoveConflict
	}
	return CheckVMOwnership(ctx, vm)
}

func releaseVMStorageSource(ctx context.Context, definitions, id string, receipt StorageMoveReceipt) (StorageMoveReceipt, error) {
	var released StorageMoveReceipt
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := Load(definitions, id)
		if err != nil {
			return err
		}
		if current.StorageMove != receipt || current.ZFSVolume != receipt.Destination {
			return ErrStorageMoveConflict
		}
		if err := SyncDefinitions(definitions); err != nil {
			return err
		}
		if !receipt.SourceReleased {
			if err := CheckVMOwnership(ctx, current); err != nil {
				return err
			}
			var err error
			if receipt.SourceSealGUID == "" {
				err = storage.ReleaseCopiedVMVolume(ctx, id, receipt.OperationID, receipt.Source, receipt.Destination, receipt.CheckpointGUID)
			} else {
				err = storage.ReleaseLiveCopiedVMVolume(ctx, id, receipt.OperationID, receipt.Source, receipt.Destination, receipt.CheckpointGUID, receipt.SourceSealGUID)
			}
			if err != nil {
				return err
			}
			current.StorageMove.SourceReleased = true
			if err := CommitEdit(definitions, current); err != nil {
				return err
			}
		}
		released = current.StorageMove
		return nil
	})
	return released, err
}
