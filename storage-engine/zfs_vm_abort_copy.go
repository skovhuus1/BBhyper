package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
		if err := to.releaseReplicatedMoveHolds(ctx, from, replicated); err != nil {
			return err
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

func (target vmVolumeTarget) releaseReplicatedMoveHolds(ctx context.Context, source vmVolumeTarget, snapshots map[string]string) error {
	var copied []struct{ snapshot, hold string }
	for snapshot := range snapshots {
		destination := target.name + "@" + snapshot
		holds, err := target.snapshotHolds(ctx, destination)
		if err != nil {
			return err
		}
		if len(holds) == 0 {
			continue
		}
		original, err := source.snapshotHolds(ctx, source.name+"@"+snapshot)
		if err != nil {
			return err
		}
		for hold := range holds {
			if !original[hold] {
				return ErrVMVolumeDependents
			}
			copied = append(copied, struct{ snapshot, hold string }{destination, hold})
		}
	}
	// Receive creates holds with new timestamps. The operation-owned replica,
	// matching snapshot GUID and surviving source hold identify the copy.
	for _, entry := range copied {
		_, releaseErr := runZFSQuery(ctx, 10*time.Second, target.tool, "release", "--", entry.hold, entry.snapshot)
		if current, err := target.snapshotHolds(ctx, entry.snapshot); err != nil || current[entry.hold] {
			return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, errors.Join(err, releaseErr))
		}
	}
	return nil
}

func (target vmVolumeTarget) snapshotHolds(ctx context.Context, snapshot string) (map[string]bool, error) {
	raw, err := runZFSQuery(ctx, 5*time.Second, target.tool, "holds", "-H", snapshot)
	if err != nil || target.checkPool(ctx) != nil {
		return nil, ErrZFSUnavailable
	}
	holds := make(map[string]bool)
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || fields[0] != snapshot || fields[1] == "" || holds[fields[1]] {
			return nil, ErrZFSUnavailable
		}
		holds[fields[1]] = true
	}
	return holds, nil
}
