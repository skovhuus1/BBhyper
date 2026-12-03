package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const vmVolumeRetirement = "org.bbhyper:vm-retirement"

// ReleaseCopiedVMVolume frees the source of a committed migration. The caller
// holds the VM definition lock and has durably assigned the destination to it.
func ReleaseCopiedVMVolume(ctx context.Context, vmID, operation string, source, destination VMVolumeRef, checkpointGUID string) error {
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
	for name, guid := range fromSnapshots {
		if toSnapshots[name] != guid || strings.ContainsAny(name, ",%") {
			return ErrVMVolumeCopyVerification
		}
	}
	if err := from.checkRetirementDependents(ctx, fromSnapshots); err != nil {
		return err
	}

	if mark == "" {
		written, err := runZFSQuery(ctx, 5*time.Second, from.tool, "get", "-Hp", "-o", "value", "written@"+checkpoint, from.name)
		if err != nil || from.checkPool(ctx) != nil {
			return ErrZFSUnavailable
		}
		if strings.TrimSpace(string(written)) != "0" {
			return ErrVMVolumeCopyVerification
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
	// Delete the validated source snapshots as one group. Snapshot protection
	// and any newly acquired clone still make OpenZFS refuse this command.
	if len(fromSnapshots) != 0 {
		tags := make([]string, 0, len(fromSnapshots))
		for tag := range fromSnapshots {
			tags = append(tags, tag)
		}
		slices.Sort(tags)
		if _, err := runZFSQuery(ctx, 30*time.Second, from.tool, "destroy", from.name+"@"+strings.Join(tags, ",")); err != nil {
			return fmt.Errorf("%w: %v", ErrZFSUnconfirmed, err)
		}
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

func (target vmVolumeTarget) releaseMoveCheckpoint(ctx context.Context, operation, expectedGUID string) error {
	tag := copySnapshotTag(operation)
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
	_, destroyErr := runZFSQuery(ctx, 30*time.Second, target.tool, "destroy", target.copySnapshot(operation))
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
