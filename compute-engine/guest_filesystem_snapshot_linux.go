package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const guestFilesystemJobs = DefinitionsDir + "/.guest-filesystems"
const guestFilesystemCompute = "/usr/lib/bbhyper/bbhyper-compute"

// StartGuestFilesystemSnapshot runs the capture outside the calling terminal.
// PID 1 invokes cleanup even when the capture process has been killed.
func StartGuestFilesystemSnapshot(ctx context.Context, vm, operation string) (string, error) {
	job := vm + "--" + operation
	if _, _, err := parseFilesystemSnapshotJob(job); err != nil {
		return "", err
	}
	if os.Geteuid() != 0 {
		return "", os.ErrPermission
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	cmd := exec.CommandContext(work, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect",
		"--unit=bbhyper-guest-filesystem-"+vm,
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=24s", "-p", "TimeoutStopSec=15s",
		"-p", "AssertPathExists=!/run/bbh-update-reboot", "-p", "UMask=0077",
		"-p", "ProtectSystem=full", "-p", "ReadWritePaths="+DefinitionsDir,
		"-p", "ProtectHome=yes", "-p", "NoNewPrivileges=yes", "-p", "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6",
		"-p", "ExecStopPost="+guestFilesystemCompute+" guest-filesystem-snapshot-recover "+job,
		"--", guestFilesystemCompute, "guest-filesystem-snapshot-run", job)
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("run filesystem snapshot: %w: %s", err, output)
	}
	return filesystemSnapshotName(operation), nil
}

func RunGuestFilesystemSnapshot(ctx context.Context, job string) error {
	vm, operation, err := parseFilesystemSnapshotJob(job)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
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
		dir := filepath.Join(guestFilesystemJobs, vm)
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
		return captureGuestFilesystemSnapshot(ctx, dir, monitor, SystemDiskPath(vm), vm, operation, invocation)
	})
}

func RecoverGuestFilesystemSnapshot(ctx context.Context, job string) error {
	vm, operation, err := parseFilesystemSnapshotJob(job)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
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
	return recoverGuestFilesystems(cleanup, dir, SocketPath(vm), operation)
}

func captureGuestFilesystemSnapshot(ctx context.Context, dir, socket, disk, vm, operation, invocation string) error {
	name := filesystemSnapshotName(operation)
	identity, err := guestFilesystemSocketIdentity(socket)
	if err != nil {
		return err
	}
	receipt := "snapshot-" + operation + ".json"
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
	err := withMonitor(ctx, socket, func(m *qmp) error {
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
		if !status.Running || status.State != "running" {
			return errFilesystemSnapshotUnavailable
		}
		medium, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		if medium.Name != systemDiskNode || medium.File != disk || medium.Image.Format != "qcow2" || medium.Image.Backing != nil {
			return errFilesystemSnapshotUnavailable
		}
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
