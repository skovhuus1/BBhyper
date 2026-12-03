package storage

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// DiscardStagedVMVolume removes an operation's replica and its own snapshot
// on the source. The caller has verified that the guest still owns the
// original disk and that QEMU has released the staged replica.
func DiscardStagedVMVolume(ctx context.Context, vmID, operation string, source VMVolumeRef, destinationPool, destinationVolume string) error {
	return discardStagedVMVolume(ctx, vmID, operation, source, destinationPool, destinationVolume, false, "")
}

// DiscardStoppedLiveMove also removes the operation's cutover seal. The caller
// has observed the guest exit and confirmed its saved disk is still the source.
func DiscardStoppedLiveMove(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, sealGUID string) error {
	if !destination.Valid() || (sealGUID != "" && !ValidZFSGUID(sealGUID)) {
		return ErrVMVolumeChanged
	}
	return discardStagedVMVolume(ctx, vmID, operation, source, destination.PoolGUID, destination.VolumeGUID, true, sealGUID)
}

func discardStagedVMVolume(ctx context.Context, vmID, operation string, source VMVolumeRef, destinationPool, destinationVolume string,
	allowSeal bool, expectedSeal string,
) error {
	if !operationID.MatchString(operation) || !source.Valid() || !ValidZFSGUID(destinationPool) ||
		source.PoolGUID == destinationPool || (destinationVolume != "" && !ValidZFSGUID(destinationVolume)) {
		return ErrVMVolumeChanged
	}
	from, err := findVMVolumeTarget(ctx, source.PoolGUID, vmID)
	if err != nil {
		return err
	}
	original, err := from.read(ctx, source.VolumeGUID)
	if err != nil {
		return err
	}
	if original.ReadOnly {
		return ErrVMVolumeChanged
	}
	snapshots, err := from.copySnapshotGUIDs(ctx)
	if err != nil {
		return err
	}
	seal := liveMoveSealTag(operation)
	sealGUID := snapshots[seal]
	if sealGUID != "" {
		if !allowSeal || (expectedSeal != "" && expectedSeal != sealGUID) {
			return ErrVMVolumeChanged
		}
		if owner, err := from.copyProperty(ctx, from.name+"@"+seal); err != nil {
			return err
		} else if owner != operation {
			return ErrVMVolumeChanged
		}
	}
	checkpointGUID := snapshots[copySnapshotTag(operation)]
	if checkpointGUID != "" {
		if owner, err := from.copyProperty(ctx, from.copySnapshot(operation)); err != nil {
			return err
		} else if owner != operation {
			return ErrVMVolumeChanged
		}
	}
	to, err := findVMVolumeTarget(ctx, destinationPool, vmID)
	if err != nil {
		return err
	}
	replica, err := to.read(ctx, destinationVolume)
	switch {
	case errors.Is(err, ErrVMVolumeNotFound):
		// If we lost the return from a previous destroy, the source
		// checkpoint still belongs to this operation and can be removed.
	case err != nil:
		return err
	default:
		if replica.ReadOnly || replica.SizeBytes != original.SizeBytes || checkpointGUID == "" ||
			(expectedSeal != "" && sealGUID != expectedSeal) {
			return ErrVMVolumeChanged
		}
		if owner, err := to.copyProperty(ctx, to.name); err != nil {
			return err
		} else if owner != operation {
			return ErrVMVolumeChanged
		}
		replicated, err := to.copySnapshotGUIDs(ctx)
		if err != nil {
			return err
		}
		for tag, guid := range replicated {
			if tag == seal || snapshots[tag] != guid {
				return ErrVMVolumeCopyVerification
			}
		}
		if err := to.checkRetirementDependents(ctx, replicated); err != nil {
			return err
		}
		if err := to.destroyMoveSnapshots(ctx, replicated); err != nil {
			return err
		}
		if _, err := to.read(ctx, replica.Ref.VolumeGUID); err != nil {
			return err
		}
		_, destroyErr := runZFSQuery(ctx, 30*time.Second, to.tool, "destroy", to.name)
		if _, err := to.read(ctx, replica.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeNotFound) {
			return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, errors.Join(err, destroyErr))
		}
	}
	if sealGUID != "" {
		if err := from.releaseOwnedSnapshot(ctx, seal, sealGUID); err != nil {
			return err
		}
	}
	if checkpointGUID == "" {
		return nil
	}
	return from.releaseMoveCheckpoint(ctx, operation, checkpointGUID)
}
