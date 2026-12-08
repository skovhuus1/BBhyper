package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const guestmount = "/usr/bin/guestmount"

var errBackupMountStopped = errors.New("backup mount stopped by request")

// MountBackupDiskReadOnly exposes one filesystem for the lifetime of the caller.
// Device discovery and parsing stay in the libguestfs appliance.
func MountBackupDiskReadOnly(ctx context.Context, point *backup.Point, diskID, device string, ready func(string) error) error {
	return mountBackupDiskReadOnly(ctx, point, diskID, device, "", ready)
}

func mountBackupDiskReadOnly(ctx context.Context, point *backup.Point, diskID, device, work string, ready func(string) error) error {
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
	if !validBackupMountDevice(device) {
		return errors.New("provide a guest filesystem device from backup filesystems")
	}
	if _, err := os.Stat(guestmount); err != nil {
		return fmt.Errorf("mounting a backup filesystem requires guestmount: %w", err)
	}
	if work == "" {
		var err error
		work, err = os.MkdirTemp("/run", backupMountUnitPrefix)
		if err != nil {
			return err
		}
		defer os.Remove(work)
	}
	err := withVerifiedBackupDiskView(ctx, point, diskID, func(view *backupDiskView) error {
		return runBackupMount(ctx, view.socket, device, work, ready)
	})
	if err == errBackupMountStopped {
		return nil
	}
	return err
}

func runBackupMount(ctx context.Context, socket, device, work string, ready func(string) error) (err error) {
	cache, err := openGuestRecoveryCache()
	if err != nil {
		return err
	}
	defer cache.Close()
	mountpoint := filepath.Join(work, "disk")
	if err := os.Mkdir(mountpoint, 0700); err != nil {
		return err
	}
	defer os.Remove(mountpoint)

	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	command := exec.Command(guestmount, "--ro", "--no-fork", "--no-sync", "--fd=3", "--format=raw",
		"-a", "nbd://?socket="+socket, "-m", device, "-o", "auto_unmount", "--", mountpoint)
	command.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin", "HOME=" + work,
		"LIBGUESTFS_BACKEND=direct", "LIBGUESTFS_CACHEDIR=" + guestRecoveryCache}
	command.ExtraFiles = []*os.File{writer}
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGTERM, Cloneflags: syscall.CLONE_NEWNET}
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	if err := command.Start(); err != nil {
		return err
	}
	_ = writer.Close()
	stopped := make(chan struct{})
	var processErr error
	go func() {
		processErr = command.Wait()
		close(stopped)
	}()
	defer func() {
		select {
		case <-stopped:
		default:
			_ = command.Process.Signal(syscall.SIGTERM)
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				_ = command.Process.Kill()
				<-stopped
			}
		}
		if unmountErr := unix.Unmount(mountpoint, unix.MNT_DETACH); unmountErr != nil &&
			!errors.Is(unmountErr, unix.EINVAL) && !errors.Is(unmountErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("release backup mount: %w", unmountErr))
		}
	}()

	mounted := make(chan error, 1)
	go func() {
		var marker [1]byte
		_, readErr := io.ReadFull(reader, marker[:])
		mounted <- readErr
	}()
	timer := time.NewTimer(5 * time.Minute)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("timed out waiting for the backup filesystem mount")
	case <-stopped:
		return errors.Join(errors.New("backup mount stopped before it was ready"), processErr, guestmountDiagnostics(&diagnostics))
	case readErr := <-mounted:
		if readErr != nil {
			select {
			case <-stopped:
				return errors.Join(readErr, processErr, guestmountDiagnostics(&diagnostics))
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return readErr
			}
		}
	}
	mountFlags := uint64(unix.MOUNT_ATTR_RDONLY | unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV | unix.MOUNT_ATTR_NOEXEC | unix.MOUNT_ATTR_NOSYMFOLLOW)
	if err := unix.MountSetattr(unix.AT_FDCWD, mountpoint, 0, &unix.MountAttr{Attr_set: mountFlags}); err != nil {
		return fmt.Errorf("protect backup mount: %w", err)
	}
	if err := ready(mountpoint); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return errBackupMountStopped
	case <-stopped:
		if processErr != nil {
			return errors.Join(processErr, guestmountDiagnostics(&diagnostics))
		}
		return nil
	}
}

func guestmountDiagnostics(output *bytes.Buffer) error {
	if message := strings.TrimSpace(output.String()); message != "" {
		return errors.New(message)
	}
	return nil
}
