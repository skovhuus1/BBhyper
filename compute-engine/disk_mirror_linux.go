//go:build linux

package compute

import (
	"context"
	"errors"
	"time"
)

var errDiskMirrorUnconfirmed = errors.New("QEMU did not confirm the paused system disk mirror")

type mirrorDisk struct {
	Node   string
	Set    int
	Volume string
	File   string `json:",omitempty"`
	Format string `json:",omitempty"`
}

type systemDiskMirror struct {
	Job            string
	Source, Target mirrorDisk
	DataDisk       VMDataDisk `json:",omitzero"`
}

func mirrorJobID(operation string) string { return "bbh-" + operation }

type diskMirrorJob struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

// commitPausedSwitch is called by the owner of the persisted cutover intent and
// the corresponding guest pause. It acknowledges the pivot only after the
// updated definition has reached stable storage. The caller can then resume.
func (mirror systemDiskMirror) commitPausedSwitch(ctx context.Context, socket, definitions, id string,
	receipt StorageMoveReceipt,
) (Definition, error) {
	if mirror.Source.Volume != receipt.Source.VolumeGUID || mirror.Target.Volume != receipt.Destination.VolumeGUID ||
		mirror.Source.Node == mirror.Target.Node || mirror.Source.Set == mirror.Target.Set ||
		!receipt.Destination.Valid() || !receipt.valid(receipt.Destination) || receipt.SourceReleased ||
		mirror.Job != receipt.OperationID {
		return Definition{}, ErrStorageMoveConflict
	}
	var assigned Definition
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := Load(definitions, id)
		if err != nil {
			return err
		}
		committed := current.StorageMove == receipt && current.ZFSVolume == receipt.Destination
		if !committed && (current.ZFSVolume != receipt.Source || current.Revision() != receipt.PreviousRevision) {
			return ErrStorageMoveConflict
		}
		if err := CheckVMOwnership(ctx, current); err != nil {
			return err
		}
		if err := mirror.pivotPaused(ctx, socket); err != nil {
			return err
		}
		if committed {
			assigned = current
			return SyncDefinitions(definitions)
		}
		assigned, err = commitStorageMove(definitions, current, receipt)
		return err
	})
	return assigned, err
}

// pivotPaused switches the attached disk while the guest is paused. The caller
// owns the pause and must persist the new disk assignment before resuming I/O.
// The retained QEMU job and attached volume identify a completed pivot even if
// the response to job-complete was lost.
func (mirror systemDiskMirror) pivotPaused(ctx context.Context, socket string) error {
	pivot := false
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var confirmed bool
		if err := withMonitor(ctx, socket, func(m *qmp) error {
			var state Status
			if err := m.call("query-status", &state); err != nil {
				return err
			}
			if state.State != "paused" || state.Running {
				return errDiskMirrorUnconfirmed
			}
			disk, err := mirror.attachedDisk(m)
			if err != nil {
				return err
			}
			job, err := mirror.currentJob(m)
			if err != nil {
				return err
			}
			targetAttached := mirror.Target.matches(disk)
			if targetAttached && job.Status == "concluded" && job.Error == "" {
				if err := mirror.Target.verifyDescriptor(m); err != nil {
					return err
				}
				confirmed = true
				return nil
			}
			if job.Status == "concluded" || (!targetAttached && !mirror.Source.matches(disk)) {
				return errDiskMirrorUnconfirmed
			}
			if job.Status == "aborting" || job.Status == "pending" || job.Status == "waiting" {
				return nil
			}
			if targetAttached || job.Status != "ready" {
				return errDiskMirrorUnconfirmed
			}
			if pivot {
				return nil
			}
			if err := mirror.Source.verifyDescriptor(m); err != nil {
				return err
			}
			if err := mirror.Target.verifyDescriptor(m); err != nil {
				return err
			}
			pivot = true
			return m.callWith("job-complete", map[string]string{"id": mirrorJobID(mirror.Job)}, nil)
		}); err != nil {
			return err
		}
		if confirmed {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (mirror systemDiskMirror) attachedDisk(m *qmp) (blockMedium, error) {
	if mirror.DataDisk == (VMDataDisk{}) {
		return qmpSystemDisk(m)
	}
	disk, err := m.attachedDataDisk(mirror.DataDisk)
	if err != nil {
		return blockMedium{}, err
	}
	if disk == nil {
		return blockMedium{}, errDiskMirrorUnconfirmed
	}
	return *disk, nil
}

func qmpSystemDisk(m *qmp) (blockMedium, error) {
	var devices []blockDevice
	if err := m.call("query-block", &devices); err != nil {
		return blockMedium{}, err
	}
	var found *blockMedium
	for _, device := range devices {
		if !isSystemDiskDevice(device.QDev) {
			continue
		}
		if found != nil || device.Removable || device.Inserted == nil || device.Inserted.ReadOnly {
			return blockMedium{}, errDiskMirrorUnconfirmed
		}
		found = device.Inserted
	}
	if found == nil {
		return blockMedium{}, errDiskMirrorUnconfirmed
	}
	return *found, nil
}

func (disk mirrorDisk) matches(medium blockMedium) bool {
	return medium.Name == disk.Node && medium.File == disk.path() &&
		(disk.Format == "" || medium.Image.Format == disk.Format)
}

func (disk mirrorDisk) verifyDescriptor(m *qmp) error {
	if disk.File != "" {
		// Path-based system disks have no transferable descriptor in QEMU.
		// The caller binds the exact managed path to its journaled file.
		return nil
	}
	present, err := disk.descriptorPresent(m)
	if !present && err == nil {
		return errDiskMirrorUnconfirmed
	}
	return err
}

func (disk mirrorDisk) descriptorPresent(m *qmp) (bool, error) {
	if disk.File != "" {
		return false, nil
	}
	fds, present, err := m.fdSet(disk.Set)
	if err != nil || !present {
		return false, err
	}
	if len(fds) != 1 || disk.Volume == "" || fds[0].Opaque != disk.Volume {
		return false, errDiskMirrorUnconfirmed
	}
	return true, nil
}

func (mirror systemDiskMirror) currentJob(m *qmp) (diskMirrorJob, error) {
	job, present, err := mirror.findJob(m)
	if !present && err == nil {
		return diskMirrorJob{}, errDiskMirrorUnconfirmed
	}
	return job, err
}

func (mirror systemDiskMirror) findJob(m *qmp) (diskMirrorJob, bool, error) {
	var jobs []diskMirrorJob
	if err := m.call("query-jobs", &jobs); err != nil {
		return diskMirrorJob{}, false, err
	}
	for _, job := range jobs {
		if job.ID == mirrorJobID(mirror.Job) {
			if job.Type != "mirror" {
				return diskMirrorJob{}, false, errDiskMirrorUnconfirmed
			}
			return job, true, nil
		}
	}
	return diskMirrorJob{}, false, nil
}
