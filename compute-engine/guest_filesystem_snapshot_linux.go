package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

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
		if !d.GuestAgentEnabled || d.ZFSVolume.Valid() || d.UbuntuAutoinstall {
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
		disk := SystemDiskPath(vm)
		if job.plan != "" {
			return rotateGuestFilesystemSnapshots(ctx, dir, monitor, disk, invocation, job, rotation)
		}
		return captureGuestFilesystemSnapshot(ctx, dir, monitor, disk, vm, job.operation, invocation)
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
	return err
}

func captureGuestFilesystemSnapshot(ctx context.Context, dir, socket, disk, vm, operation, invocation string) error {
	name := filesystemSnapshotName(operation)
	identity, err := guestFilesystemSocketIdentity(socket)
	if err != nil {
		return err
	}
	receipt := filesystemSnapshotReceipt(operation)
	var saved string
	found, err := namedGuestFilesystemSnapshot(ctx, socket, disk, vm, name, identity, false)
	if err != nil {
		return err
	}
	if err := readPrivateJobRecord(dir, receipt, &saved); err == nil {
		if saved != name || !found {
			return errors.New("the confirmed guest filesystem snapshot could not be found")
		}
		return SyncDefinitions(dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if found {
		return errors.New("the guest filesystem snapshot exists without a confirmed capture")
	}
	err = withFrozenGuestFilesystems(ctx, dir, socket, operation, invocation, func(work context.Context) error {
		_, err := namedGuestFilesystemSnapshot(work, socket, disk, vm, name, identity, true)
		return err
	})
	if err != nil {
		return err
	}
	return writePrivateJobRecord(dir, receipt, name)
}

func namedGuestFilesystemSnapshot(ctx context.Context, socket, disk, vm, name string,
	identity guestFilesystemSocket, create bool,
) (bool, error) {
	var found bool
	err := withGuestFilesystemDisk(ctx, socket, disk, vm, identity, func(m *qmp, medium blockMedium) error {
		for _, snapshot := range medium.Image.Snapshots {
			if snapshot.Name == name {
				found = true
				break
			}
		}
		if !create {
			return nil
		}
		if found {
			return errors.New("the guest filesystem snapshot name is already in use")
		}
		return m.callWith("blockdev-snapshot-internal-sync", map[string]string{"device": systemDiskNode, "name": name}, nil)
	})
	return found, err
}

func withGuestFilesystemDisk(ctx context.Context, socket, disk, vm string, identity guestFilesystemSocket,
	work func(*qmp, blockMedium) error,
) error {
	return withGuestFilesystemDiskState(ctx, socket, disk, vm, identity, false, work)
}

func withGuestFilesystemDiskState(ctx context.Context, socket, disk, vm string, identity guestFilesystemSocket, allowPaused bool,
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
		if medium.Name != systemDiskNode || medium.File != disk || medium.Image.Format != "qcow2" || medium.Image.Backing != nil {
			return errFilesystemSnapshotUnavailable
		}
		return work(m, medium)
	})
}
