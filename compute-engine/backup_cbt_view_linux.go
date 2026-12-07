package compute

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"virtualization-platform/backup-engine"
)

const (
	backupViewSocket        = "backup.sock"
	backupBitmapGranularity = 64 << 10
)

func (bitmap qcow2DiskBitmap) usable() bool {
	return bitmap.Granularity == backupBitmapGranularity && slices.Equal(bitmap.Flags, []string{"auto"})
}

func backupDiskOwner(disk openDiskImport) *syscall.Credential {
	if disk.info.Uid == 0 && disk.info.Gid == 0 {
		return nil
	}
	return &syscall.Credential{Uid: disk.info.Uid, Gid: disk.info.Gid}
}

type backupDiskView struct {
	ctx    context.Context
	cancel context.CancelFunc
	work   string
	socket string
	done   <-chan error
}

func openBackupDiskView(ctx context.Context, disk openDiskImport, bitmap string) (*backupDiskView, error) {
	return openReadOnlyDiskView(ctx, disk, "qcow2", bitmap)
}

func openReadOnlyDiskView(ctx context.Context, disk openDiskImport, format, bitmap string) (_ *backupDiskView, err error) {
	work, err := os.MkdirTemp("/tmp", "bbh-backup-")
	if err != nil {
		return nil, err
	}
	operation, cancel := context.WithCancel(ctx)
	view := &backupDiskView{ctx: operation, cancel: cancel, work: work, socket: filepath.Join(work, backupViewSocket)}
	defer func() {
		if err != nil {
			view.Close()
		}
	}()
	// Pass the listening socket by descriptor. The QEMU process uses the
	// VM disk's UID but never gets access to the root-owned socket directory.
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: view.socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	socket, err := listener.File()
	_ = listener.Close()
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	sandbox := diskToolSandbox{credential: backupDiskOwner(disk), socketActivation: true}
	args := []string{"--read-only", "--persistent", "--shared=2", "--format=" + format}
	if bitmap != "" {
		args = append(args, "--bitmap="+bitmap)
	}
	args = append(args, importTarget)
	command := sandbox.command(operation, []*os.File{socket, disk.file}, guestFilesystemNBD, args...)
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	if err := command.Start(); err != nil {
		return nil, err
	}
	_ = socket.Close()
	done := make(chan error, 1)
	view.done = done
	go func() {
		done <- command.Wait()
		close(done)
	}()
	if err := waitGuestFilesystemView(operation, view.socket, done, &diagnostics); err != nil {
		return nil, err
	}
	return view, nil
}

func (view *backupDiskView) Close() {
	view.cancel()
	if view.done != nil {
		<-view.done
	}
	_ = os.RemoveAll(view.work)
}

func (view *backupDiskView) ranges(bitmap string, capacity uint64) ([]backup.DiskRange, error) {
	return readBackupNBDMap(view.ctx, view.socket, bitmap, capacity)
}
