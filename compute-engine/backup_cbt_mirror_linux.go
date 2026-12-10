package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// The retained mirror job keeps both nodes available after the pivot. Copy
// the source map only after the switch has drained I/O, while the guest is
// still paused and before committing the new assignment.
func (move localMoveJournal) carryLiveBackupCheckpoint(ctx context.Context, socket string, vm Definition) error {
	mirror := move.Mirror
	source, err := move.Source.opened(ctx, vm, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := verifyMoveDiskStamp(source, move.SourceStamp); err != nil {
		return err
	}
	target, err := move.Target.openedTarget(ctx, vm, mirror.Job)
	if err != nil {
		return err
	}
	defer target.Close()
	if err := verifyMoveDiskStamp(target, move.TargetStamp); err != nil {
		return err
	}
	var transferred bool
	err = withMonitor(ctx, socket, func(m *qmp) error {
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return err
		}
		if status.Running || status.State != "paused" {
			return errDiskMirrorUnconfirmed
		}
		attached, err := mirror.attachedDisk(m)
		if err != nil || !mirror.Target.matches(attached) {
			return errors.Join(errDiskMirrorUnconfirmed, err)
		}
		if err := mirror.Source.verifyCheckpointFile(m, source); err != nil {
			return err
		}
		if err := mirror.Target.verifyCheckpointFile(m, target); err != nil {
			return err
		}
		var nodes []blockMedium
		if err := m.call("query-named-block-nodes", &nodes); err != nil {
			return err
		}
		var candidates map[string]bool
		for _, node := range nodes {
			if mirror.Source.matches(node) {
				candidates = persistentMirrorBitmaps(node)
				break
			}
		}
		if candidates == nil {
			return errors.New("QEMU no longer exposes the verified source node")
		}
		names, err := mirror.mergeBackupBitmaps(m, attached, candidates)
		if err != nil || len(names) == 0 {
			return err
		}
		current, err := mirror.attachedDisk(m)
		if err != nil || !mirror.Target.matches(current) {
			return errors.Join(errDiskMirrorUnconfirmed, err)
		}
		valid := persistentMirrorBitmaps(current)
		for _, name := range names {
			if !valid[name] {
				return errDiskMirrorUnconfirmed
			}
		}
		transferred = true
		return nil
	})
	if err != nil || !transferred {
		return err
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(source.Fd()), &info); err != nil {
		return err
	}
	origin := backupCheckpointIdentity(diskConverterInput(source, info), vm.ID, move.Source.Data.ID)
	if err := setBackupCheckpointIdentity(target, vm.ID, move.Source.Data.ID, origin); err != nil {
		return err
	}
	return target.Sync()
}

func (mirror systemDiskMirror) mergeBackupBitmaps(m *qmp, target blockMedium, sources map[string]bool) ([]string, error) {
	existing := make(map[string]runtimeDiskBitmap, len(target.Bitmaps))
	for _, bitmap := range target.Bitmaps {
		existing[bitmap.Name] = bitmap
	}
	type bitmapAction struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	var actions []bitmapAction
	var names []string
	for name := range sources {
		if prior, ok := existing[name]; ok {
			if !usableMirrorBitmap(prior) {
				continue
			}
		} else {
			actions = append(actions, bitmapAction{"block-dirty-bitmap-add", map[string]any{
				"node": mirror.Target.Node, "name": name, "granularity": backupBitmapGranularity, "persistent": true,
			}})
		}
		actions = append(actions, bitmapAction{"block-dirty-bitmap-merge", map[string]any{
			"node": mirror.Target.Node, "target": name, "bitmaps": []map[string]string{{"node": mirror.Source.Node, "name": name}},
		}})
		names = append(names, name)
	}
	if len(actions) == 0 {
		return nil, nil
	}
	if err := m.callWith("transaction", map[string]any{"actions": actions}, nil); err != nil {
		return nil, err
	}
	return names, nil
}

func (disk mirrorDisk) verifyCheckpointFile(m *qmp, file *os.File) error {
	if disk.File == "" {
		fds, present, err := m.fdSet(disk.Set)
		if err != nil || !present || len(fds) != 1 || fds[0].Opaque != disk.Volume {
			return errors.Join(errDiskMirrorUnconfirmed, err)
		}
		return verifyLiveDataDiskFile(m, file, fds[0].FD)
	}
	pid, err := qmpPeerPID(m)
	if err != nil {
		return err
	}
	descriptors := fmt.Sprintf("/proc/%d/fd", pid)
	expected, err := file.Stat()
	if err != nil {
		return err
	}
	files, err := os.ReadDir(descriptors)
	if err != nil {
		return err
	}
	for _, descriptor := range files {
		actual, err := os.Stat(filepath.Join(descriptors, descriptor.Name()))
		if err == nil && os.SameFile(actual, expected) {
			return nil
		}
	}
	return errDiskMirrorUnconfirmed
}

func persistentMirrorBitmaps(block blockMedium) map[string]bool {
	result := make(map[string]bool)
	for _, bitmap := range block.Bitmaps {
		if managedBackupBitmap(bitmap.Name) && usableMirrorBitmap(bitmap) {
			result[bitmap.Name] = true
		}
	}
	return result
}

func usableMirrorBitmap(bitmap runtimeDiskBitmap) bool {
	return bitmap.Persistent && bitmap.Recording && !bitmap.Inconsistent && !bitmap.Busy && bitmap.Granularity == backupBitmapGranularity
}
