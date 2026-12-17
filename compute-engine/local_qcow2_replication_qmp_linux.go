package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"virtualization-platform/backup-engine"
)

const (
	liveReplicaFirstFDSet     = 1024
	liveReplicaJobPrefix      = "bbh-replica-"
	liveReplicaTransferBitmap = "bbh-replica-transfer"
)

var errLiveReplicaUnconfirmed = errors.New("QEMU did not confirm the live replica capture")

type liveReplicaCapture struct {
	socket    string
	operation string
	identity  guestFilesystemSocket
	started   bool
}

type liveReplicaAction struct {
	Kind string         `json:"type"`
	Data map[string]any `json:"data"`
}

func liveReplicaJob(operation string, slot int) string {
	return liveReplicaJobPrefix + operation + "-" + strconv.Itoa(slot)
}

func liveReplicaNode(job string) string {
	hash := sha256.Sum256([]byte(job))
	return fmt.Sprintf("repl-%x", hash[:12])
}

func (capture liveReplicaCapture) monitor(ctx context.Context, work func(*qmp) error) error {
	return withMonitor(ctx, capture.socket, func(m *qmp) error {
		if err := requireGuestFilesystemSocket(capture.socket, capture.identity); err != nil {
			return err
		}
		return work(m)
	})
}

func (capture liveReplicaCapture) sourceDisks(ctx context.Context, vm Definition, layout ManagedVMState,
	device uint64, base *backup.Point, prefix string,
) ([]liveReplicaDisk, error) {
	disks := make([]liveReplicaDisk, 0, len(vm.DataDisks)+1)
	err := capture.monitor(ctx, func(m *qmp) error {
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return err
		}
		if !status.Running || status.State != "running" {
			return errLiveReplicaNeedsRunning
		}
		_, system, err := managedSystemDisk(m, vm.systemDiskLocation(SystemDiskPath(vm.ID)))
		if err != nil {
			return err
		}
		if !system.Image.supportsGrowth() || system.Driver != "qcow2" || system.BackingDepth != 0 ||
			system.Image.VirtualSize != vm.SystemDiskBytes() {
			return errLiveReplicaLayout
		}
		medium, err := qmpSystemDisk(m)
		if err != nil || medium.Name != system.Name || medium.File != system.File {
			return errors.Join(errLiveReplicaUnconfirmed, err)
		}
		systemFile, err := openSystemDiskForBackupTracking(ctx, vm, layout)
		if err != nil {
			return err
		}
		defer systemFile.file.Close()
		if uint64(systemFile.info.Dev) == device {
			return ErrReplicaSourceFilesystem
		}
		verify := mirrorDisk{File: system.File}
		if set, ok := mirrorDescriptorSet(system.File); ok {
			verify = mirrorDisk{Set: set, Volume: vm.systemDiskIdentity()}
		}
		if err := verify.verifyCheckpointFile(m, systemFile.file); err != nil {
			return err
		}
		systemDisk, err := liveReplicaSourceDisk(vm.ID, "", 0, vm.SystemDiskBytes(), systemFile, medium, base, prefix)
		if err != nil {
			return err
		}
		disks = append(disks, systemDisk)
		for _, data := range vm.DataDisks {
			if data == (VMDataDisk{}) {
				continue
			}
			disk, err := liveReplicaDataDisk(ctx, m, vm.ID, data, layout, device, base, prefix)
			if err != nil {
				return err
			}
			disks = append(disks, disk)
		}
		return nil
	})
	return disks, err
}

func liveReplicaDataDisk(ctx context.Context, m *qmp, vmID string, disk VMDataDisk, layout ManagedVMState,
	device uint64, base *backup.Point, prefix string,
) (liveReplicaDisk, error) {
	runtime, err := m.dataDiskLayout(disk)
	if err != nil || !runtime.attached || runtime.block == nil || runtime.medium == nil || !runtime.medium.Image.supportsGrowth() {
		return liveReplicaDisk{}, errors.Join(errLiveReplicaLayout, err)
	}
	file, err := openDataDiskForBackupTracking(ctx, vmID, disk, layout)
	if err != nil {
		return liveReplicaDisk{}, err
	}
	defer file.file.Close()
	if uint64(file.info.Dev) == device {
		return liveReplicaDisk{}, ErrReplicaSourceFilesystem
	}
	if err := verifyLiveDataDiskFile(m, file.file, runtime.fd); err != nil {
		return liveReplicaDisk{}, err
	}
	return liveReplicaSourceDisk(vmID, disk.ID, int(disk.Slot), disk.SizeGiB<<30, file, *runtime.block, base, prefix)
}

func liveReplicaSourceDisk(vmID, id string, slot int, size uint64, file openDiskImport, medium blockMedium,
	base *backup.Point, prefix string,
) (liveReplicaDisk, error) {
	identity := backupCheckpointIdentity(file, vmID, id)
	disk := liveReplicaDisk{sourceDevice: uint64(file.info.Dev), id: id, slot: slot, bytes: size, source: medium.Name, identity: identity}
	if identity != "" && base != nil {
		metadata, previousSize := base.Manifest.ChunkedDisk, base.Manifest.VirtualBytes
		if id != "" {
			data := base.Manifest.ChunkedDataDisks[id]
			metadata, previousSize = &data.ChunkedDisk, data.VirtualBytes
		}
		if metadata != nil && previousSize == size && metadata.SourceIdentity == identity {
			for _, bitmap := range medium.Bitmaps {
				if bitmap.Name == prefix+base.Manifest.ID && bitmap.Persistent && bitmap.Recording &&
					!bitmap.Inconsistent && !bitmap.Busy && bitmap.Granularity == backup.DiskChunkBytes {
					disk.base = bitmap.Name
					break
				}
			}
		}
	}
	var err error
	disk.identity, err = armBackupCheckpointIdentity(file, vmID, id, identity)
	return disk, err
}

func (capture liveReplicaCapture) start(ctx context.Context, disks []liveReplicaDisk, bitmap string) error {
	return capture.monitor(ctx, func(m *qmp) error {
		var actions []liveReplicaAction
		for _, disk := range disks {
			target, err := capture.attachScratch(m, disk)
			if err != nil {
				return err
			}
			// A failed previous attempt can leave a bitmap without a point.
			// Never reset the bitmap of the selected, committed base.
			var nodes []blockMedium
			if err := m.call("query-named-block-nodes", &nodes); err != nil {
				return err
			}
			for _, node := range nodes {
				if node.Name == disk.source {
					for _, old := range node.Bitmaps {
						if old.Name == bitmap {
							if err := removeLiveReplicaBitmap(m, disk.source, bitmap); err != nil {
								return err
							}
						}
					}
				}
			}
			actions = append(actions, liveReplicaAction{"block-dirty-bitmap-add", map[string]any{
				"node": disk.source, "name": bitmap, "persistent": true, "granularity": backup.DiskChunkBytes,
			}})
			options := map[string]any{"device": disk.source, "target": target,
				"job-id": liveReplicaJob(capture.operation, disk.slot), "sync": "full", "auto-dismiss": false,
				"on-source-error": "report", "on-target-error": "report"}
			if disk.base != "" {
				actions = append(actions, liveReplicaAction{"block-dirty-bitmap-add", map[string]any{
					"node": target, "name": liveReplicaTransferBitmap, "persistent": true, "granularity": backup.DiskChunkBytes,
				}}, liveReplicaAction{"block-dirty-bitmap-merge", map[string]any{
					"node": target, "target": liveReplicaTransferBitmap, "bitmaps": []map[string]string{{"node": disk.source, "name": disk.base}},
				}})
				options["sync"], options["bitmap"], options["bitmap-mode"] = "bitmap", disk.base, "never"
			}
			actions = append(actions, liveReplicaAction{"blockdev-backup", options})
		}
		// QEMU permits only backup actions in grouped completion mode. The
		// transaction makes bitmap changes and starting all captures atomic.
		// We require every job to complete before publishing the point.
		return m.callWith("transaction", map[string]any{"actions": actions}, nil)
	})
}

func (capture liveReplicaCapture) attachScratch(m *qmp, disk liveReplicaDisk) (string, error) {
	job := liveReplicaJob(capture.operation, disk.slot)
	target := mirrorDisk{Set: liveReplicaFirstFDSet + disk.slot, Volume: job, Node: liveReplicaNode(job), Format: "qcow2"}
	_, present, err := m.fdSet(target.Set)
	if err != nil || present {
		return "", errors.Join(errLiveReplicaUnconfirmed, err)
	}
	options, err := qemuBlock(target.Node, "qcow2", "file", target.path(), false, false)
	if err != nil {
		return "", err
	}
	if err := m.addFileToFDSet(disk.scratch.file, target.Set, job); err != nil {
		return "", err
	}
	if err := target.verifyCheckpointFile(m, disk.scratch.file); err != nil {
		return "", err
	}
	return target.Node, m.callWith("blockdev-add", json.RawMessage(options), nil)
}

func (capture liveReplicaCapture) wait(ctx context.Context, disks []liveReplicaDisk) error {
	return observeMirror(ctx, capture.socket, func(m *qmp) (bool, error) {
		if err := requireGuestFilesystemSocket(capture.socket, capture.identity); err != nil {
			return false, err
		}
		var jobs []diskMirrorJob
		if err := m.call("query-jobs", &jobs); err != nil {
			return false, err
		}
		finished := 0
		for _, disk := range disks {
			job, found := liveReplicaJobState(jobs, liveReplicaJob(capture.operation, disk.slot))
			if !found || job.Type != "backup" || job.Error != "" {
				return false, fmt.Errorf("%w: %s", errLiveReplicaUnconfirmed, job.Error)
			}
			if job.Status == "concluded" {
				finished++
			}
		}
		return finished == len(disks), nil
	})
}

func liveReplicaJobState(jobs []diskMirrorJob, id string) (diskMirrorJob, bool) {
	for _, job := range jobs {
		if job.ID == id {
			return job, true
		}
	}
	return diskMirrorJob{}, false
}

// Reap this VM's reserved replica descriptors before copying, and on every
// exit after preparation. The per-VM lock excludes another live capture.
func (capture liveReplicaCapture) reap(ctx context.Context) error {
	return observeMirror(ctx, capture.socket, func(m *qmp) (bool, error) {
		if err := requireGuestFilesystemSocket(capture.socket, capture.identity); err != nil {
			return false, err
		}
		var jobs []diskMirrorJob
		if err := m.call("query-jobs", &jobs); err != nil {
			return false, err
		}
		for slot := 0; slot <= MaxVMDataDiskSlots; slot++ {
			set := liveReplicaFirstFDSet + slot
			fds, exists, err := m.fdSet(set)
			if err != nil {
				return false, err
			}
			if !exists {
				continue
			}
			if len(fds) != 1 || !validLiveReplicaJob(fds[0].Opaque, slot) {
				return false, errLiveReplicaUnconfirmed
			}
			id := fds[0].Opaque
			if job, found := liveReplicaJobState(jobs, id); found {
				if job.Type != "backup" {
					return false, errLiveReplicaUnconfirmed
				}
				if job.Status == "aborting" {
					return false, nil
				}
				if job.Status != "concluded" {
					return false, m.callWith("job-cancel", map[string]string{"id": id}, nil)
				}
				if err := m.callWith("job-dismiss", map[string]string{"id": id}, nil); err != nil {
					return false, err
				}
			}
			target := mirrorDisk{Set: set, Volume: id, Node: liveReplicaNode(id), Format: "qcow2"}
			if err := target.detach(m); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

func validLiveReplicaJob(id string, slot int) bool {
	operation, prefixed := strings.CutPrefix(id, liveReplicaJobPrefix)
	operation, suffixed := strings.CutSuffix(operation, "-"+strconv.Itoa(slot))
	return prefixed && suffixed && ValidID(operation)
}

func removeLiveReplicaBitmap(m *qmp, node, bitmap string) error {
	return m.callWith("block-dirty-bitmap-remove", map[string]string{"node": node, "name": bitmap}, nil)
}

func (capture liveReplicaCapture) retire(ctx context.Context, disks []liveReplicaDisk, prefix, keep string) {
	_ = capture.monitor(ctx, func(m *qmp) error {
		var nodes []blockMedium
		if err := m.call("query-named-block-nodes", &nodes); err != nil {
			return err
		}
		for _, node := range nodes {
			for _, disk := range disks {
				if node.Name != disk.source {
					continue
				}
				for _, bitmap := range node.Bitmaps {
					id, owned := strings.CutPrefix(bitmap.Name, prefix)
					if owned && ValidID(id) && bitmap.Name != keep && !bitmap.Busy {
						if err := removeLiveReplicaBitmap(m, node.Name, bitmap.Name); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}
