//go:build linux

package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

func systemDiskMirrorPlan(ctx context.Context, socket, operation, source, target string) (systemDiskMirror, error) {
	if source == "" || source == target {
		return systemDiskMirror{}, ErrStorageMoveConflict
	}
	return planDiskMirror(ctx, socket, operation, VMDataDisk{}, mirrorDisk{Volume: source},
		mirrorDisk{Volume: target}, zfsSystemDiskFDSet, mirrorSpareFDSet)
}

// planDiskMirror selects the device by its stable guest identity. The two
// descriptor slots belong exclusively to that disk and alternate per move.
func planDiskMirror(ctx context.Context, socket, operation string, data VMDataDisk,
	source, target mirrorDisk, primary, spare int,
) (systemDiskMirror, error) {
	if !ValidID(operation) || target.Volume == "" || (data != (VMDataDisk{}) && !data.Valid()) ||
		(source.File == "") == (source.Volume == "") {
		return systemDiskMirror{}, ErrStorageMoveConflict
	}
	plan := systemDiskMirror{Job: operation, DataDisk: data}
	err := withMonitor(ctx, socket, func(m *qmp) error {
		attached, err := plan.attachedDisk(m)
		if err != nil {
			return err
		}
		if attached.Name == "" || attached.Image.Backing != nil {
			return errDiskMirrorUnconfirmed
		}
		source.Node, target.Set = attached.Name, primary
		if source.File == "" {
			fdset, ok := mirrorDescriptorSet(attached.File)
			if !ok || (fdset != primary && fdset != spare) {
				return errDiskMirrorUnconfirmed
			}
			source.Set, target.Set = fdset, primary+spare-fdset
		} else if attached.Name != systemDiskNode || data != (VMDataDisk{}) {
			return errDiskMirrorUnconfirmed
		}
		if !source.matches(attached) {
			return errDiskMirrorUnconfirmed
		}
		if err := source.verifyDescriptor(m); err != nil {
			return err
		}
		// QEMU caps a block-node name at 31 characters.
		target.Node = "move-" + strings.ReplaceAll(operation, "-", "")[:24]
		if target.Node == source.Node {
			return errDiskMirrorUnconfirmed
		}
		plan.Source, plan.Target = source, target
		return nil
	})
	return plan, err
}

func dataDiskMirrorPlan(ctx context.Context, socket, operation string, disk VMDataDisk) (systemDiskMirror, error) {
	identity := mirrorDisk{Volume: disk.opaque(), Format: "qcow2"}
	return planDiskMirror(ctx, socket, operation, disk, identity, identity, disk.fdSet(), disk.mirrorFDSet())
}

func mirrorDescriptorSet(path string) (int, bool) {
	value, ok := strings.CutPrefix(path, "/dev/fdset/")
	if !ok {
		return 0, false
	}
	set, err := strconv.Atoi(value)
	return set, err == nil && strconv.Itoa(set) == value
}

// startTransfer can be retried after any acknowledged or unacknowledged QMP
// command. It never replaces a node or descriptor belonging to another disk.
func (mirror systemDiskMirror) startTransfer(ctx context.Context, socket, fileDriver string, discard bool,
	speed int64, openTarget func() (*os.File, error),
) error {
	var present bool
	if err := withMonitor(ctx, socket, func(m *qmp) error {
		if err := mirror.verifyAttached(m, mirror.Source); err != nil {
			return err
		}
		var err error
		present, err = mirror.Target.descriptorPresent(m)
		return err
	}); err != nil {
		return err
	}
	var file *os.File
	if !present {
		var err error
		file, err = openTarget()
		if err != nil {
			return err
		}
		defer file.Close()
	}
	format := mirror.Target.Format
	if format == "" {
		format = "raw"
	}
	options, err := qemuBlock(mirror.Target.Node, format, fileDriver, mirror.Target.path(), false, discard)
	if err != nil {
		return err
	}
	return withMonitor(ctx, socket, func(m *qmp) error {
		if err := mirror.verifyAttached(m, mirror.Source); err != nil {
			return err
		}
		job, active, err := mirror.findJob(m)
		if err != nil {
			return err
		}
		if active {
			if job.Status == "concluded" || job.Error != "" {
				return errDiskMirrorUnconfirmed
			}
			return mirror.Target.verifyDescriptor(m)
		}
		node, err := mirror.Target.nodePresent(m)
		if err != nil {
			return err
		}
		present, err := mirror.Target.descriptorPresent(m)
		if err != nil {
			return err
		}
		if !present {
			if node || file == nil {
				return errDiskMirrorUnconfirmed
			}
			if err := m.addFileToFDSet(file, mirror.Target.Set, mirror.Target.Volume); err != nil {
				return err
			}
		}
		if !node {
			if err := m.callWith("blockdev-add", json.RawMessage(options), nil); err != nil {
				return err
			}
		}
		return m.callWith("blockdev-mirror", map[string]any{
			"device": mirror.Source.Node, "target": mirror.Target.Node, "job-id": mirrorJobID(mirror.Job),
			"sync": "full", "speed": speed, "auto-dismiss": false,
			"on-source-error": "report", "on-target-error": "report",
		}, nil)
	})
}

func (mirror systemDiskMirror) waitTransferReady(ctx context.Context, socket string) error {
	return observeMirror(ctx, socket, func(m *qmp) (bool, error) {
		job, err := mirror.currentJob(m)
		if err != nil {
			return false, err
		}
		if job.Status == "concluded" || job.Error != "" {
			return false, errDiskMirrorUnconfirmed
		}
		if job.Status != "ready" {
			return false, nil
		}
		return true, errors.Join(mirror.verifyAttached(m, mirror.Source), mirror.Target.verifyDescriptor(m))
	})
}

// cancelTransfer proves the source is still attached before both canceling
// the QEMU job and removing the target. It is safe to repeat after cleanup.
func (mirror systemDiskMirror) cancelTransfer(ctx context.Context, socket string) error {
	sent := false
	return observeMirror(ctx, socket, func(m *qmp) (bool, error) {
		if err := mirror.verifyAttached(m, mirror.Source); err != nil {
			return false, err
		}
		job, active, err := mirror.findJob(m)
		if err != nil {
			return false, err
		}
		switch {
		case !active:
			return true, mirror.Target.detach(m)
		case job.Status == "concluded":
			return true, mirror.removeUnusedDisk(m, mirror.Target, true)
		case !sent && job.Status != "aborting":
			sent = true
			return false, m.callWith("job-cancel", map[string]string{"id": mirrorJobID(mirror.Job)}, nil)
		default:
			return false, nil
		}
	})
}

// finishTransfer is only called after the target assignment has been fsynced.
// It releases the QEMU handles to the old volume before ZFS can remove it.
func (mirror systemDiskMirror) finishTransfer(ctx context.Context, socket string) error {
	return withMonitor(ctx, socket, func(m *qmp) error {
		if err := mirror.verifyAttached(m, mirror.Target); err != nil {
			return err
		}
		job, active, err := mirror.findJob(m)
		if err != nil {
			return err
		}
		if active && (job.Status != "concluded" || job.Error != "") {
			return errDiskMirrorUnconfirmed
		}
		return mirror.removeUnusedDisk(m, mirror.Source, active)
	})
}

func (mirror systemDiskMirror) removeUnusedDisk(m *qmp, unused mirrorDisk, jobPresent bool) error {
	if jobPresent {
		if err := m.callWith("job-dismiss", map[string]string{"id": mirrorJobID(mirror.Job)}, nil); err != nil {
			return err
		}
	}
	return unused.detach(m)
}

func (disk mirrorDisk) detach(m *qmp) error {
	node, err := disk.nodePresent(m)
	if err != nil {
		return err
	}
	descriptor, err := disk.descriptorPresent(m)
	if err != nil {
		return err
	}
	if node {
		if !descriptor && disk.File == "" {
			return errDiskMirrorUnconfirmed
		}
		if err := m.callWith("blockdev-del", map[string]string{"node-name": disk.Node}, nil); err != nil {
			return err
		}
	}
	if descriptor {
		return m.callWith("remove-fd", map[string]int{"fdset-id": disk.Set}, nil)
	}
	return nil
}

func (disk mirrorDisk) path() string {
	if disk.File != "" {
		return disk.File
	}
	return "/dev/fdset/" + strconv.Itoa(disk.Set)
}

func (mirror systemDiskMirror) verifyAttached(m *qmp, disk mirrorDisk) error {
	attached, err := mirror.attachedDisk(m)
	if err != nil {
		return err
	}
	if !disk.matches(attached) {
		return errDiskMirrorUnconfirmed
	}
	return disk.verifyDescriptor(m)
}

func (disk mirrorDisk) nodePresent(m *qmp) (bool, error) {
	var nodes []blockMedium
	if err := m.call("query-named-block-nodes", &nodes); err != nil {
		return false, err
	}
	for _, node := range nodes {
		if node.Name == disk.Node {
			if !disk.matches(node) || node.ReadOnly {
				return false, errDiskMirrorUnconfirmed
			}
			return true, nil
		}
	}
	return false, nil
}

func observeMirror(ctx context.Context, socket string, observe func(*qmp) (bool, error)) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		var done bool
		if err := withMonitor(ctx, socket, func(m *qmp) error {
			var err error
			done, err = observe(m)
			return err
		}); err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
