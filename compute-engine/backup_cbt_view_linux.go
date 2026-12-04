package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"virtualization-platform/backup-engine"
)

const (
	backupBitmapTool        = "/usr/bin/nbdinfo"
	backupViewSocket        = "backup.sock"
	backupBitmapGranularity = 64 << 10
	maxBackupBitmapBytes    = 16 << 20
)

type qcow2DiskBitmap struct {
	Name        string   `json:"name"`
	Flags       []string `json:"flags"`
	Granularity uint64   `json:"granularity"`
}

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

func openBackupDiskView(ctx context.Context, disk openDiskImport, bitmap string) (_ *backupDiskView, err error) {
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
	args := []string{"--read-only", "--persistent", "--shared=2", "--format=qcow2"}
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
	sandbox := diskToolSandbox{socketDirectory: view.work}
	uri := "nbd+unix:///?socket=" + diskToolSocketDirectory + "/" + backupViewSocket
	ctx, cancel := context.WithCancel(view.ctx)
	defer cancel()
	command := sandbox.command(ctx, nil, backupBitmapTool,
		"--json", "--map=qemu:dirty-bitmap:"+bitmap, uri)
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	if err := command.Start(); err != nil {
		return nil, err
	}
	limited := &io.LimitedReader{R: stdout, N: maxBackupBitmapBytes + 1}
	dirty, readErr := decodeBackupBitmap(limited, capacity)
	if limited.N == 0 {
		readErr = errors.New("QEMU backup bitmap exceeds the response limit")
	}
	if readErr != nil {
		cancel()
	}
	processErr := command.Wait()
	if readErr != nil || processErr != nil {
		return nil, fmt.Errorf("read QEMU backup bitmap: %w: %s", errors.Join(readErr, processErr), strings.TrimSpace(diagnostics.String()))
	}
	return dirty, nil
}

func decodeBackupBitmap(input io.Reader, capacity uint64) ([]backup.DiskRange, error) {
	decoder := json.NewDecoder(input)
	if start, err := decoder.Token(); err != nil || start != json.Delim('[') {
		return nil, errors.New("invalid QEMU bitmap response")
	}
	var covered uint64
	dirty := make([]backup.DiskRange, 0)
	for decoder.More() {
		var extent struct {
			Offset *uint64 `json:"offset"`
			Length *uint64 `json:"length"`
			Type   *uint64 `json:"type"`
		}
		if err := decoder.Decode(&extent); err != nil {
			return nil, err
		}
		if extent.Offset == nil || extent.Length == nil || extent.Type == nil || *extent.Offset != covered ||
			*extent.Length == 0 || *extent.Length > capacity-covered || *extent.Type > 1 {
			return nil, errors.New("invalid QEMU bitmap range")
		}
		start := covered
		covered += *extent.Length
		if covered != capacity && covered%backupBitmapGranularity != 0 {
			return nil, errors.New("unaligned QEMU bitmap range")
		}
		if *extent.Type == 1 {
			dirty = append(dirty, backup.DiskRange{Offset: start, Length: *extent.Length})
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim(']') ||
		covered != capacity || capacity == 0 || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("QEMU bitmap does not describe the whole backup disk")
	}
	return dirty, nil
}
