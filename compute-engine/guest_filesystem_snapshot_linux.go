package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const guestFilesystemJobs = DefinitionsDir + "/.guest-filesystems"
const guestFilesystemUnit = "bbhyper-guest-filesystem@"
const guestFilesystemUnitPath = "/etc/systemd/system/" + guestFilesystemUnit + ".service"

// StartGuestFilesystemSnapshot runs the capture outside the calling terminal.
// PID 1 invokes cleanup even when the capture process has been killed.
func StartGuestFilesystemSnapshot(ctx context.Context, vm, operation string) (string, error) {
	if !ValidID(vm) || !ValidID(operation) {
		return "", errors.New("the snapshot job requires valid VM and operation identifiers")
	}
	return startGuestFilesystemSnapshotUnit(ctx, vm+"--"+operation)
}

// StartGuestFilesystemRotation runs one capture and enforces that plan's retention.
func StartGuestFilesystemRotation(ctx context.Context, vm, operation, plan string, keep int) (string, error) {
	return startGuestFilesystemSnapshotUnit(ctx, vm+"--"+operation+"--"+plan+"--"+strconv.Itoa(keep))
}

func startGuestFilesystemSnapshotUnit(ctx context.Context, instance string) (string, error) {
	job, err := parseFilesystemSnapshotJob(instance)
	if err != nil {
		return "", err
	}
	if os.Geteuid() != 0 {
		return "", os.ErrPermission
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	if err := ensureGuestFilesystemSnapshotUnit(work); err != nil {
		return "", err
	}
	unit := guestFilesystemUnit + instance + ".service"
	cmd := exec.CommandContext(work, "/usr/bin/systemctl", "--no-ask-password", "start", unit)
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("run filesystem snapshot %s: %w: %s", unit, err, output)
	}
	return filesystemSnapshotName(job.operation), nil
}

// Older update agents can install the new compute binary before they know this
// template. The host command provisions it directly using PID 1's local link.
func ensureGuestFilesystemSnapshotUnit(ctx context.Context) error {
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if err := runtimeFile(guestFilesystemUnitPath); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		data, err := hostos.VMTransfer.ReadFile("rootfs" + guestFilesystemUnitPath)
		if err != nil {
			return err
		}
		if err := installRuntimeFile(guestFilesystemUnitPath, data, 0644); err != nil {
			return err
		}
		if output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("load filesystem snapshot unit: %w: %s", err, output)
		}
		return nil
	})
}

func RunGuestFilesystemSnapshot(ctx context.Context, instance string) error {
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
	if ValidID(instance) {
		return runManagedFilesystemSnapshot(ctx, instance)
	}
	job, err := parseFilesystemSnapshotJob(instance)
	if err != nil {
		return err
	}
	return runGuestFilesystemSnapshot(ctx, job)
}

func runGuestFilesystemSnapshot(ctx context.Context, job filesystemSnapshotJob) error {
	vm := job.vm
	dir := filepath.Join(guestFilesystemJobs, vm)
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if job.revision != "" && trustedImportDir(guestFilesystemJobs) && trustedImportDir(dir) {
			// A crash can occur after rotation is confirmed and before the
			// agent job receipt is saved. Replay the original revision.
			rotation, err := readFilesystemRotation(dir, job)
			if err == nil && rotation.Complete {
				return SyncDefinitions(dir)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		d, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		if job.revision != "" && d.Revision() != job.revision {
			return errFilesystemSnapshotRevision
		}
		if !d.GuestAgentEnabled || d.ZFSVolume.Valid() || d.UbuntuAutoinstall || d.DataDisks != (VMDataDisks{}) {
			return errFilesystemSnapshotUnavailable
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm); err != nil {
			return err
		}
		if err := CheckVMOwnership(ctx, d); err != nil {
			return err
		}
		for _, path := range []string{guestFilesystemJobs, dir} {
			err := os.Mkdir(path, 0700)
			if err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			if !trustedImportDir(path) {
				return os.ErrPermission
			}
			if err == nil {
				if err := SyncDefinitions(filepath.Dir(path)); err != nil {
					return err
				}
			}
		}
		var rotation filesystemRotation
		if job.plan != "" {
			rotation, err = reserveFilesystemRotation(dir, job)
			if err != nil {
				return err
			}
			if rotation.Complete {
				return SyncDefinitions(dir)
			}
		} else if _, err := os.Lstat(filepath.Join(dir, filesystemRotationRecord(job.operation))); err == nil {
			return errors.New("the snapshot operation is already bound to a retention plan")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		invocation, err := vmServiceInvocation(ctx, vm)
		if err != nil {
			return err
		}
		monitor := SocketPath(vm)
		recovery, stop := context.WithTimeout(ctx, 7*time.Second)
		err = reconcileGuestFilesystemIntent(recovery, dir, monitor, invocation)
		stop()
		if err != nil {
			return err
		}
		disk := d.systemDiskLocation(SystemDiskPath(vm))
		if job.plan != "" {
			return rotateGuestFilesystemSnapshots(ctx, dir, monitor, invocation, disk, d, job, rotation)
		}
		return captureGuestFilesystemSnapshot(ctx, dir, monitor, disk, d, job.operation, invocation)
	})
}

func RecoverGuestFilesystemSnapshot(ctx context.Context, instance string) error {
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
	if ValidID(instance) {
		return recoverManagedFilesystemSnapshot(ctx, instance)
	}
	job, err := parseFilesystemSnapshotJob(instance)
	if err != nil {
		return err
	}
	return recoverGuestFilesystemSnapshot(ctx, job.vm, job.operation)
}

func recoverGuestFilesystemSnapshot(ctx context.Context, vm, operation string) error {
	dir := filepath.Join(guestFilesystemJobs, vm)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if !trustedImportDir(guestFilesystemJobs) {
		return os.ErrPermission
	}
	cleanup, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if !trustedImportDir(dir) {
		return os.ErrPermission
	}
	err := recoverGuestFilesystems(cleanup, dir, SocketPath(vm), operation)
	if errors.Is(err, errGuestFilesystemInUse) {
		// A later snapshot already owns the guest. Its unit handles its thaw.
		return nil
	}
	if err != nil {
		return err
	}
	pending := filepath.Join(dir, snapshotStagePrefix+operation)
	if _, err := os.Lstat(pending); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return WithDefinitionLock(cleanup, DefinitionsDir, true, func() error {
		if _, err := os.Lstat(pending); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		definition, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		monitor, disk := SocketPath(vm), definition.systemDiskLocation(SystemDiskPath(vm))
		identity, err := guestFilesystemSocketIdentity(monitor)
		if err != nil {
			return err
		}
		snapshot, err := namedGuestFilesystemSnapshot(cleanup, monitor, disk, vm, filesystemSnapshotName(operation), identity, false)
		if err != nil {
			return err
		}
		return discardUnconfirmedFilesystemSnapshot(cleanup, dir, pending, monitor, vm, disk, identity, snapshot)
	})
}

func readFilesystemCaptureReceipt(dir, generation string) (blockSnapshot, error) {
	var raw json.RawMessage
	receipt := filesystemSnapshotReceipt(generation)
	if err := readPrivateJobRecord(dir, receipt, &raw); err != nil {
		return blockSnapshot{}, err
	}
	var snapshot blockSnapshot
	if err := json.Unmarshal(raw, &snapshot.Name); err != nil {
		if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.ID == "" || len(snapshot.ID) > 128 {
			return blockSnapshot{}, errors.New("invalid filesystem snapshot receipt")
		}
	}
	if snapshot.Name != filesystemSnapshotName(generation) {
		return blockSnapshot{}, errors.New("the filesystem snapshot does not match its receipt")
	}
	return snapshot, nil
}

func captureGuestFilesystemSnapshot(ctx context.Context, dir, socket string, disk systemDiskLocation, vm Definition, operation, invocation string) error {
	name := filesystemSnapshotName(operation)
	identity, err := guestFilesystemSocketIdentity(socket)
	if err != nil {
		return err
	}
	receipt := filesystemSnapshotReceipt(operation)
	pending := filepath.Join(dir, snapshotStagePrefix+operation)
	found, err := namedGuestFilesystemSnapshot(ctx, socket, disk, vm.ID, name, identity, false)
	if err != nil {
		return err
	}
	if saved, err := readFilesystemCaptureReceipt(dir, operation); err == nil {
		if found.ID == "" || (saved.ID != "" && saved.ID != found.ID) {
			return errors.New("the confirmed guest filesystem snapshot could not be found")
		}
		if saved.ID != "" {
			if err := verifyFilesystemCaptureState(dir, vm.ID, operation, saved.ID); err != nil {
				return err
			}
		}
		return SyncDefinitions(dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	state, err := readGuestFilesystemState(dir, vm.ID, operation)
	if err == nil {
		if found.ID == "" || found.ID != state.SnapshotID {
			return errors.New("the guest filesystem snapshot was replaced before confirmation")
		}
		return writePrivateJobRecord(dir, receipt, found)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(pending); err == nil {
		if err := discardUnconfirmedFilesystemSnapshot(ctx, dir, pending, socket, vm.ID, disk, identity, found); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if found.ID != "" {
		return errors.New("the guest filesystem snapshot exists without a capture record")
	}
	if err := os.Mkdir(pending, 0700); err != nil {
		return err
	}
	if err := SyncDefinitions(dir); err != nil {
		return err
	}
	err = withFrozenGuestFilesystems(ctx, dir, socket, operation, invocation, func(work context.Context) error {
		snapshot, files, err := stageGuestFilesystemFirmware(work, vm, filepath.Dir(disk.file), pending, func() (blockSnapshot, error) {
			return namedGuestFilesystemSnapshot(work, socket, disk, vm.ID, name, identity, true)
		})
		if err != nil {
			return err
		}
		found = snapshot
		state := guestFilesystemState{Definition: vm, Generation: operation, SnapshotID: found.ID, Files: files}
		if !state.valid(vm.ID, operation) {
			return errors.New("invalid filesystem snapshot state")
		}
		return writePrivateJobRecord(pending, snapshotStateFile, state)
	})
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		snapshot, lookupErr := namedGuestFilesystemSnapshot(cleanup, socket, disk, vm.ID, name, identity, false)
		if lookupErr == nil {
			lookupErr = discardUnconfirmedFilesystemSnapshot(cleanup, dir, pending, socket, vm.ID, disk, identity, snapshot)
		}
		return errors.Join(err, lookupErr)
	}
	path := filepath.Join(dir, snapshotStatePrefix+operation)
	if err := unix.Renameat2(unix.AT_FDCWD, pending, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	if err := SyncDefinitions(dir); err != nil {
		return err
	}
	return writePrivateJobRecord(dir, receipt, found)
}

func verifyFilesystemCaptureState(dir, vm, operation, diskID string) error {
	state, err := readGuestFilesystemState(dir, vm, operation)
	if err != nil {
		return err
	}
	if state.SnapshotID != diskID {
		return errors.New("snapshot state refers to a different disk snapshot")
	}
	return nil
}

func discardUnconfirmedFilesystemSnapshot(ctx context.Context, dir, pending, socket, vm string, disk systemDiskLocation,
	identity guestFilesystemSocket, snapshot blockSnapshot,
) error {
	if !trustedImportDir(pending) {
		return os.ErrPermission
	}
	if snapshot.ID != "" {
		if err := withGuestFilesystemDisk(ctx, socket, disk, vm, identity, func(m *qmp, _ blockMedium) error {
			return deleteGuestFilesystemSnapshot(m, snapshot)
		}); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(pending); err != nil {
		return err
	}
	return SyncDefinitions(dir)
}

func namedGuestFilesystemSnapshot(ctx context.Context, socket string, disk systemDiskLocation, vm, name string,
	identity guestFilesystemSocket, create bool,
) (blockSnapshot, error) {
	var found blockSnapshot
	err := withGuestFilesystemDisk(ctx, socket, disk, vm, identity, func(m *qmp, medium blockMedium) error {
		found = findGuestFilesystemSnapshot(medium, name)
		if !create {
			return nil
		}
		if found.ID != "" {
			return errors.New("the guest filesystem snapshot name is already in use")
		}
		if err := m.callWith("blockdev-snapshot-internal-sync", map[string]string{"device": systemDiskNode, "name": name}, nil); err != nil {
			return err
		}
		medium, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		found = findGuestFilesystemSnapshot(medium, name)
		if found.ID == "" {
			return errors.New("QEMU did not confirm the created filesystem snapshot")
		}
		return nil
	})
	return found, err
}

func findGuestFilesystemSnapshot(medium blockMedium, name string) blockSnapshot {
	for _, snapshot := range medium.Image.Snapshots {
		if snapshot.Name == name {
			return snapshot
		}
	}
	return blockSnapshot{}
}

func deleteGuestFilesystemSnapshot(m *qmp, snapshot blockSnapshot) error {
	args := map[string]string{"device": systemDiskNode, "id": snapshot.ID, "name": snapshot.Name}
	var deleted blockSnapshot
	if err := m.callWith("blockdev-snapshot-delete-internal-sync", args, &deleted); err != nil {
		return fmt.Errorf("expire snapshot %s: %w", snapshot.Name, err)
	}
	if deleted != snapshot {
		return fmt.Errorf("QEMU returned a different snapshot while expiring %s", snapshot.Name)
	}
	return nil
}

func withGuestFilesystemDisk(ctx context.Context, socket string, disk systemDiskLocation, vm string, identity guestFilesystemSocket,
	work func(*qmp, blockMedium) error,
) error {
	return withGuestFilesystemDiskState(ctx, socket, disk, vm, identity, false, work)
}

func withGuestFilesystemDiskState(ctx context.Context, socket string, disk systemDiskLocation, vm string, identity guestFilesystemSocket, allowPaused bool,
	work func(*qmp, blockMedium) error,
) error {
	return withMonitor(ctx, socket, func(m *qmp) error {
		if err := requireGuestFilesystemSocket(socket, identity); err != nil {
			return err
		}
		var uuid struct{ UUID string }
		if err := m.call("query-uuid", &uuid); err != nil {
			return err
		}
		if uuid.UUID != vm {
			return errFilesystemSnapshotUnavailable
		}
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return err
		}
		if !(status.Running && status.State == "running") && !(allowPaused && status.State == "paused") {
			return errFilesystemSnapshotUnavailable
		}
		medium, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		if medium.Image.Format != "qcow2" || medium.Image.Backing != nil {
			return errFilesystemSnapshotUnavailable
		}
		matches, err := disk.matches(m, systemDiskMedium{blockMedium: medium, Driver: medium.Image.Format})
		if err != nil {
			return err
		}
		if !matches {
			return errFilesystemSnapshotUnavailable
		}
		return work(m, medium)
	})
}
