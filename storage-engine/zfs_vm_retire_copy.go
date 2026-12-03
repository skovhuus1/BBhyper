package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const vmVolumeRetirement = "org.bbhyper:vm-retirement"

func liveMoveSealTag(operation string) string { return "bbhyper-cutover-" + operation }

// SealVMVolumeForLiveMove records the source head while the guest is paused
// and the QEMU mirror is synchronized. The source-only seal lets retirement
// detect writes after cutover even though the copied checkpoint is older.
func SealVMVolumeForLiveMove(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, checkpointGUID string) (string, error) {
	if !operationID.MatchString(operation) || !source.Valid() || !destination.Valid() || !ValidZFSGUID(checkpointGUID) ||
		source.PoolGUID == destination.PoolGUID {
		return "", ErrVMVolumeChanged
	}
	from, err := findVMVolumeTarget(ctx, source.PoolGUID, vmID)
	if err != nil {
		return "", err
	}
	to, err := findVMVolumeTarget(ctx, destination.PoolGUID, vmID)
	if err != nil {
		return "", err
	}
	original, err := from.read(ctx, source.VolumeGUID)
	if err != nil {
		return "", err
	}
	copy, err := to.read(ctx, destination.VolumeGUID)
	if err != nil {
		return "", err
	}
	if original.ReadOnly || copy.ReadOnly || original.SizeBytes != copy.SizeBytes {
		return "", ErrVMVolumeChanged
	}
	if owner, err := to.copyProperty(ctx, to.name); err != nil {
		return "", err
	} else if owner != operation {
		return "", ErrVMVolumeChanged
	}
	sourceSnapshots, err := from.copySnapshotGUIDs(ctx)
	if err != nil {
		return "", err
	}
	destinationSnapshots, err := to.copySnapshotGUIDs(ctx)
	if err != nil {
		return "", err
	}
	seal := liveMoveSealTag(operation)
	checkpoint := copySnapshotTag(operation)
	delete(sourceSnapshots, seal)
	if sourceSnapshots[checkpoint] != checkpointGUID || !maps.Equal(sourceSnapshots, destinationSnapshots) {
		return "", ErrVMVolumeCopyVerification
	}
	if err := from.ensureOperationSnapshot(ctx, seal, operation); err != nil {
		return "", err
	}
	sealedSnapshots, err := from.copySnapshotGUIDs(ctx)
	if err != nil {
		return "", err
	}
	sealGUID := sealedSnapshots[seal]
	delete(sealedSnapshots, seal)
	if !ValidZFSGUID(sealGUID) || sealGUID == checkpointGUID || !maps.Equal(sourceSnapshots, sealedSnapshots) {
		return "", ErrVMVolumeCopyVerification
	}
	return sealGUID, nil
}

// ReleaseCopiedVMVolume frees the source of a committed migration. The caller
// holds the VM definition lock and has durably assigned the destination to it.
func ReleaseCopiedVMVolume(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, checkpointGUID string) error {
	return releaseCopiedVMVolume(ctx, vmID, operation, source, destination, checkpointGUID, "")
}

// ReleaseLiveCopiedVMVolume additionally requires the exact source-only seal
// created while the synchronized QEMU mirror was paused.
func ReleaseLiveCopiedVMVolume(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, checkpointGUID, sourceSealGUID string) error {
	if !ValidZFSGUID(sourceSealGUID) || sourceSealGUID == checkpointGUID {
		return ErrVMVolumeChanged
	}
	return releaseCopiedVMVolume(ctx, vmID, operation, source, destination, checkpointGUID, sourceSealGUID)
}

func releaseCopiedVMVolume(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, checkpointGUID, sourceSealGUID string) error {
	if !operationID.MatchString(operation) || !source.Valid() || !destination.Valid() || !ValidZFSGUID(checkpointGUID) ||
		source.PoolGUID == destination.PoolGUID {
		return ErrVMVolumeChanged
	}
	to, err := findVMVolumeTarget(ctx, destination.PoolGUID, vmID)
	if err != nil {
		return err
	}
	copy, err := to.read(ctx, destination.VolumeGUID)
	if err != nil {
		return err
	}
	if copy.ReadOnly {
		return ErrVMVolumeChanged
	}
	if owner, err := to.copyProperty(ctx, to.name); err != nil {
		return err
	} else if owner != operation {
		return ErrVMVolumeChanged
	}
	from, err := findVMVolumeTarget(ctx, source.PoolGUID, vmID)
	if err != nil {
		return err
	}
	original, err := from.read(ctx, source.VolumeGUID)
	if errors.Is(err, ErrVMVolumeNotFound) {
		return to.releaseMoveCheckpoint(ctx, operation, checkpointGUID)
	}
	if err != nil {
		return err
	}
	if copy.SizeBytes < original.SizeBytes {
		return ErrVMVolumeCopyVerification
	}

	mark, err := from.moveProperty(ctx, vmVolumeRetirement, from.name)
	if err != nil {
		return err
	}
	if (mark != "" && mark != operation) || (mark == operation && !original.ReadOnly) || (mark == "" && original.ReadOnly) {
		return ErrVMVolumeChanged
	}
	fromSnapshots, err := from.copySnapshotGUIDs(ctx)
	if err != nil {
		return err
	}
	toSnapshots, err := to.copySnapshotGUIDs(ctx)
	if err != nil {
		return err
	}
	checkpoint := copySnapshotTag(operation)
	if toSnapshots[checkpoint] != checkpointGUID || (mark == "" && fromSnapshots[checkpoint] != checkpointGUID) {
		return ErrVMVolumeCopyVerification
	}
	var seal string
	if sourceSealGUID != "" {
		seal = liveMoveSealTag(operation)
		if got := fromSnapshots[seal]; got == "" {
			if mark == "" || len(fromSnapshots) != 0 {
				return ErrVMVolumeCopyVerification
			}
		} else {
			if got != sourceSealGUID || toSnapshots[seal] != "" {
				return ErrVMVolumeCopyVerification
			}
			if owner, err := from.copyProperty(ctx, from.name+"@"+seal); err != nil {
				return err
			} else if owner != operation {
				return ErrVMVolumeChanged
			}
		}
	}
	for name, guid := range fromSnapshots {
		if name == seal {
			continue
		}
		if toSnapshots[name] != guid || strings.ContainsAny(name, ",%") {
			return ErrVMVolumeCopyVerification
		}
	}
	if err := from.checkRetirementDependents(ctx, fromSnapshots); err != nil {
		return err
	}

	writeCheck := checkpoint
	if seal != "" {
		writeCheck = seal
	}
	if mark == "" {
		if err := from.verifyUnchangedSince(ctx, writeCheck); err != nil {
			return err
		}
		if _, err := runZFSQuery(ctx, 10*time.Second, from.tool, "set", "readonly=on", vmVolumeRetirement+"="+operation, from.name); err != nil {
			return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, err)
		}
	}
	current, err := from.read(ctx, source.VolumeGUID)
	if err != nil {
		return err
	}
	if latest, err := from.moveProperty(ctx, vmVolumeRetirement, from.name); err != nil {
		return err
	} else if !current.ReadOnly || latest != operation {
		return ErrVMVolumeChanged
	}
	if fromSnapshots[writeCheck] != "" {
		if err := from.verifyUnchangedSince(ctx, writeCheck); err != nil {
			return err
		}
	}
	// Delete the validated source snapshots as one group. Snapshot protection
	// and any newly acquired clone still make OpenZFS refuse this command.
	if err := from.destroyMoveSnapshots(ctx, fromSnapshots); err != nil {
		return err
	}
	// This command has no recursive flag. If another snapshot or dependent
	// appeared after validation it leaves the exact source volume in place.
	if value, err := from.read(ctx, source.VolumeGUID); err != nil || !value.ReadOnly {
		return ErrZFSUnconfirmed
	}
	_, destroyErr := runZFSQuery(ctx, 30*time.Second, from.tool, "destroy", from.name)
	if _, err := from.read(ctx, source.VolumeGUID); errors.Is(err, ErrVMVolumeNotFound) {
		return to.releaseMoveCheckpoint(ctx, operation, checkpointGUID)
	}
	return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, destroyErr)
}

func (target vmVolumeTarget) destroyMoveSnapshots(ctx context.Context, snapshots map[string]string) error {
	if len(snapshots) == 0 {
		return nil
	}
	tags := make([]string, 0, len(snapshots))
	for tag := range snapshots {
		if strings.ContainsAny(tag, ",%") {
			return ErrVMVolumeCopyVerification
		}
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	if _, err := runZFSQuery(ctx, 30*time.Second, target.tool, "destroy", target.name+"@"+strings.Join(tags, ",")); err != nil {
		return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, err)
	}
	return nil
}

func (target vmVolumeTarget) verifyUnchangedSince(ctx context.Context, tag string) error {
	written, err := runZFSQuery(ctx, 5*time.Second, target.tool, "get", "-Hp", "-o", "value", "written@"+tag, target.name)
	if err != nil || target.checkPool(ctx) != nil {
		return ErrZFSUnavailable
	}
	if strings.TrimSpace(string(written)) != "0" {
		return ErrVMVolumeCopyVerification
	}
	return nil
}

func (target vmVolumeTarget) releaseMoveCheckpoint(ctx context.Context, operation, expectedGUID string) error {
	return target.releaseOwnedSnapshot(ctx, copySnapshotTag(operation), expectedGUID)
}

func (target vmVolumeTarget) releaseOwnedSnapshot(ctx context.Context, tag, expectedGUID string) error {
	snapshots, err := target.copySnapshotGUIDs(ctx)
	if err != nil {
		return err
	}
	if snapshots[tag] == "" {
		return nil
	}
	if snapshots[tag] != expectedGUID {
		return ErrVMVolumeChanged
	}
	_, destroyErr := runZFSQuery(ctx, 30*time.Second, target.tool, "destroy", target.name+"@"+tag)
	if current, err := target.copySnapshotGUIDs(ctx); err != nil || current[tag] != "" {
		return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, destroyErr)
	}
	return nil
}

func (target vmVolumeTarget) checkRetirementDependents(ctx context.Context, snapshots map[string]string) error {
	bookmarks, err := runZFSQuery(ctx, 5*time.Second, target.tool, "list", "-Hp", "-d", "1", "-t", "bookmark", "-o", "name", target.name)
	if err != nil || target.checkPool(ctx) != nil {
		return ErrZFSUnavailable
	}
	if len(strings.TrimSpace(string(bookmarks))) != 0 {
		return ErrVMVolumeDependents
	}
	if len(snapshots) == 0 {
		return nil
	}
	raw, err := runZFSQuery(ctx, 5*time.Second, target.tool, "get", "-Hp", "-r", "-t", "snapshot", "-o", "name,property,value",
		"userrefs,clones", target.name)
	if err != nil || target.checkPool(ctx) != nil {
		return ErrZFSUnavailable
	}
	seen := make(map[string]uint8, len(snapshots))
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return ErrZFSUnavailable
		}
		tag, belongs := strings.CutPrefix(fields[0], target.name+"@")
		if !belongs || snapshots[tag] == "" {
			return ErrVMVolumeCopyVerification
		}
		switch fields[1] {
		case "userrefs":
			if fields[2] != "0" {
				return ErrVMVolumeDependents
			}
			seen[tag] |= 1
		case "clones":
			if fields[2] != "-" {
				return ErrVMVolumeDependents
			}
			seen[tag] |= 2
		default:
			return ErrZFSUnavailable
		}
	}
	for tag := range snapshots {
		if seen[tag] != 3 {
			return ErrZFSUnavailable
		}
	}
	return nil
}
