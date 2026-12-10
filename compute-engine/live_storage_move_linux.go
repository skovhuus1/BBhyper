//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/storage-engine"
)

type liveStorageMove struct {
	DestinationPool string             `json:"destinationPool"`
	Receipt         StorageMoveReceipt `json:"receipt"`
	Mirror          systemDiskMirror   `json:"mirror,omitzero"`
	Switching       bool               `json:"switching,omitempty"`
}

func liveMoveName(id string) string { return ".live-storage-move-" + id + ".json" }

// EnsureVMStorageMoveIdle fences starts and mutations while a storage change
// or backup replacement is publishing. The caller holds the definition lock.
func EnsureVMStorageMoveIdle(definitions, id string) error {
	if !ValidID(id) {
		return ErrStorageMoveConflict
	}
	if _, err := os.Lstat(filepath.Join(definitions, backupReplacementName(id))); err == nil {
		return ErrVMBackupReplacementInProgress
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := os.Lstat(filepath.Join(definitions, liveMoveName(id)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := ensureDataDiskTransferIdle(definitions, id); err != nil {
			return err
		}
		if err := ensureDataDiskRemovalIdle(definitions, id); err != nil {
			return err
		}
		return ensureDataDiskResizeIdle(definitions, id)
	case err != nil:
		return err
	default:
		return ErrVMStorageMoveInProgress
	}
}

func readLiveStorageMove(definitions, id string, input StorageMoveInput) (liveStorageMove, error) {
	var move liveStorageMove
	err := readPrivateJobRecord(definitions, liveMoveName(id), &move)
	if err != nil {
		return liveStorageMove{}, err
	}
	receipt := move.Receipt
	if receipt.OperationID != input.OperationID || receipt.PreviousRevision != input.Revision ||
		move.DestinationPool != input.DestinationPoolGUID || !receipt.Source.Valid() ||
		receipt.Source.PoolGUID == move.DestinationPool || receipt.SourceReleased {
		return liveStorageMove{}, ErrStorageMoveConflict
	}
	if move.Mirror == (systemDiskMirror{}) {
		if move.Switching || receipt.Destination != (storage.VMVolumeRef{}) || receipt.CheckpointGUID != "" || receipt.SourceSealGUID != "" {
			return liveStorageMove{}, ErrStorageMoveConflict
		}
	} else if receipt.Destination.PoolGUID != move.DestinationPool || !receipt.valid(receipt.Destination) ||
		move.Mirror.Job != input.OperationID || move.Mirror.Source.Volume != receipt.Source.VolumeGUID ||
		move.Mirror.Target.Volume != receipt.Destination.VolumeGUID || (!move.Switching && receipt.SourceSealGUID != "") {
		return liveStorageMove{}, ErrStorageMoveConflict
	}
	return move, nil
}

func writeLiveStorageMove(definitions, id string, move liveStorageMove) error {
	return savePrivateJobRecord(definitions, liveMoveName(id), move, true)
}

func clearLiveStorageMove(definitions, id string) error {
	if err := os.Remove(filepath.Join(definitions, liveMoveName(id))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncDefinitions(definitions)
}

// moveLiveVMStorage keeps the source attached until QEMU confirms a paused
// pivot. A durable journal fences native startup until the new disk assignment
// and the QEMU attachment agree. This runs under the host storage-job lock.
func moveLiveVMStorage(ctx context.Context, definitions, id string, input StorageMoveInput, markSwitching func(liveStorageMove) error) (Definition, error) {
	if !input.Valid(id) {
		return Definition{}, ErrStorageMoveConflict
	}
	before, move, err := prepareLiveStorageMove(ctx, definitions, id, input)
	if err != nil {
		return Definition{}, err
	}
	if move == (liveStorageMove{}) {
		return before, nil
	}
	if before.StorageMove.OperationID != input.OperationID {
		state, err := PowerState(ctx, id)
		if err != nil {
			return Definition{}, err
		}
		if state == "stopped" || state == "failed" {
			if err := discardUncommittedLiveMove(ctx, definitions, before, input, move, true); err != nil {
				return Definition{}, err
			}
			return Definition{}, ErrLiveStorageMoveStopped
		}
	}
	socket := SocketPath(id)
	if !move.Switching {
		move, err = mirrorLiveStorage(ctx, socket, definitions, before, input, move, markSwitching)
		if err != nil {
			return Definition{}, err
		}
	}
	return finishLiveStorageSwitch(ctx, socket, definitions, id, input, move)
}

func prepareLiveStorageMove(ctx context.Context, definitions, id string, input StorageMoveInput) (Definition, liveStorageMove, error) {
	var current Definition
	var move liveStorageMove
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		var err error
		current, err = Load(definitions, id)
		if err != nil {
			return err
		}
		move, err = readLiveStorageMove(definitions, id, input)
		if err == nil {
			return CheckVMOwnership(ctx, current)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if current.StorageMove.OperationID == input.OperationID {
			if current.StorageMove.PreviousRevision != input.Revision ||
				current.StorageMove.Destination.PoolGUID != input.DestinationPoolGUID || current.StorageMove.SourceSealGUID == "" {
				return ErrStorageMoveConflict
			}
			return SyncDefinitions(definitions)
		}
		if err := verifyStorageMoveDefinition(ctx, definitions, current, input); err != nil {
			return err
		}
		state, err := PowerState(ctx, id)
		if err != nil {
			return err
		}
		if state != "running" {
			return ErrLiveStorageMoveInactive
		}
		move = liveStorageMove{DestinationPool: input.DestinationPoolGUID, Receipt: StorageMoveReceipt{
			OperationID: input.OperationID, PreviousRevision: input.Revision, Source: current.ZFSVolume,
		}}
		return writePrivateJobRecord(definitions, liveMoveName(id), move)
	})
	return current, move, err
}

func discardUncommittedLiveMove(ctx context.Context, definitions string, before Definition, input StorageMoveInput, move liveStorageMove, stopped bool) error {
	if (move.Switching && !stopped) || before.ZFSVolume != move.Receipt.Source {
		return ErrStorageMoveConflict
	}
	if err := verifyStorageMoveDefinition(ctx, definitions, before, input); err != nil {
		return err
	}
	var err error
	if move.Switching {
		err = storage.DiscardStoppedLiveMove(ctx, before.ID, input.OperationID, before.ZFSVolume, move.Receipt.Destination, move.Receipt.SourceSealGUID)
	} else {
		err = storage.DiscardStagedVMVolume(ctx, before.ID, input.OperationID, before.ZFSVolume, input.DestinationPoolGUID, move.Receipt.Destination.VolumeGUID)
	}
	if err != nil {
		return err
	}
	return clearLiveStorageMove(definitions, before.ID)
}

func mirrorLiveStorage(ctx context.Context, socket, definitions string, before Definition, input StorageMoveInput, move liveStorageMove,
	markSwitching func(liveStorageMove) error,
) (liveStorageMove, error) {
	if err := verifyStorageMoveDefinition(ctx, definitions, before, input); err != nil {
		return move, err
	}
	if before.ZFSVolume != move.Receipt.Source {
		return move, ErrStorageMoveConflict
	}
	if move.Mirror == (systemDiskMirror{}) {
		replica, err := storage.StageVMVolumeHistory(ctx, before.ID, input.OperationID, before.ZFSVolume,
			input.DestinationPoolGUID, before.SystemDiskBytes(), input.Requirements)
		if err != nil {
			return move, err
		}
		plan, err := systemDiskMirrorPlan(ctx, socket, input.OperationID, before.ZFSVolume.VolumeGUID, replica.Ref.VolumeGUID)
		if err != nil {
			return move, err
		}
		move.Mirror = plan
		move.Receipt.Destination = replica.Ref
		move.Receipt.CheckpointGUID = replica.CheckpointGUID
		if err := writeLiveStorageMove(definitions, before.ID, move); err != nil {
			return move, err
		}
	}
	openTarget := func() (*os.File, error) {
		disk, err := storage.OpenVMVolumeDevice(ctx, before.ID, move.Receipt.Destination, before.SystemDiskBytes())
		if err == nil {
			err = lockZFSSystemDisk(ctx, disk)
			if err != nil {
				disk.Close()
			}
		}
		return disk, err
	}
	if err := move.Mirror.startTransfer(ctx, socket, "host_device", true, 0, openTarget); err != nil {
		return move, err
	}
	if err := move.Mirror.waitTransferReady(ctx, socket); err != nil {
		return move, err
	}
	if err := storage.CheckVMVolumeStoragePolicy(ctx, before.ID, move.Receipt.Destination, before.SystemDiskBytes(), input.Requirements.VMStorageConstraints); err != nil {
		return move, err
	}
	move.Switching = true
	return move, markSwitching(move)
}

func finishLiveStorageSwitch(ctx context.Context, socket, definitions, id string, input StorageMoveInput, move liveStorageMove) (Definition, error) {
	current, err := Load(definitions, id)
	if err != nil {
		return Definition{}, err
	}
	if current.StorageMove != move.Receipt || current.ZFSVolume != move.Receipt.Destination {
		if err := verifyStorageMoveDefinition(ctx, definitions, current, input); err != nil {
			return Definition{}, err
		}
		if err := pauseLiveStorageGuest(ctx, socket); err != nil {
			return Definition{}, err
		}
		if move.Receipt.SourceSealGUID == "" {
			if err := move.Mirror.waitTransferReady(ctx, socket); err != nil {
				return Definition{}, err
			}
			seal, err := storage.SealVMVolumeForLiveMove(ctx, id, input.OperationID, move.Receipt.Source,
				move.Receipt.Destination, move.Receipt.CheckpointGUID)
			if err != nil {
				return Definition{}, err
			}
			move.Receipt.SourceSealGUID = seal
			if err := writeLiveStorageMove(definitions, id, move); err != nil {
				return Definition{}, err
			}
		}
		current, err = move.Mirror.commitPausedSwitch(ctx, socket, definitions, id, move.Receipt)
		if err != nil {
			return Definition{}, err
		}
	}
	status, err := PowerState(ctx, id)
	if err != nil {
		return Definition{}, err
	}
	switch status {
	case "paused", "running":
		if err := move.Mirror.finishTransfer(ctx, socket); err != nil {
			return Definition{}, err
		}
		if status == "paused" {
			if err := Apply(ctx, socket, "resume"); err != nil {
				return Definition{}, err
			}
			if state, err := State(ctx, socket); err != nil || !state.Running {
				return Definition{}, errDiskMirrorUnconfirmed
			}
		}
	case "stopped", "failed":
		// If QEMU exited after the saved assignment, a future start can
		// safely use the target. There are no old QEMU handles to release.
	default:
		return Definition{}, errDiskMirrorUnconfirmed
	}
	return current, clearLiveStorageMove(definitions, id)
}

func pauseLiveStorageGuest(ctx context.Context, socket string) error {
	return withMonitor(ctx, socket, func(m *qmp) error {
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return err
		}
		switch status.State {
		case "running":
			return m.call("stop", nil)
		case "paused":
			return nil
		default:
			return errDiskMirrorUnconfirmed
		}
	})
}
