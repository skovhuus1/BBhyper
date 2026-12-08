//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const ConsoleFrameLimit = 12 << 20
const consolePreviewDirectory = "/run/bbhyper-console-preview"

func CaptureConsoleFrame(ctx context.Context, id string) ([]byte, error) {
	if _, err := Load(DefinitionsDir, id); err != nil {
		return nil, err
	}
	return captureConsoleFrame(ctx, SocketPath(id), consolePreviewDirectory)
}

func captureConsoleFrame(ctx context.Context, socket, previewDir string) ([]byte, error) {
	runtime := filepath.Dir(socket)
	info, err := os.Lstat(runtime)
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("invalid VM runtime directory")
	}
	work, err := os.MkdirTemp(previewDir, "preview-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(work)
	workFD, err := unix.Open(work, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(workFD)
	if err := unix.Fchown(workFD, int(owner.Uid), int(owner.Gid)); err != nil {
		return nil, err
	}

	path := filepath.Join(work, "frame.png")
	defer unix.Unlinkat(workFD, "frame.png", 0)
	if err := withMonitor(ctx, socket, func(monitor *qmp) error {
		return monitor.callWith("screendump", map[string]string{"filename": path, "format": "png"}, nil)
	}); err != nil {
		return nil, err
	}

	fd, err := unix.Openat(workFD, "frame.png", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 8 || info.Size() > ConsoleFrameLimit {
		return nil, errors.New("invalid console frame file")
	}
	frame, err := io.ReadAll(io.LimitReader(file, ConsoleFrameLimit+1))
	if err != nil {
		return nil, err
	}
	if len(frame) > ConsoleFrameLimit || !bytes.HasPrefix(frame, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, errors.New("invalid console frame image")
	}
	return frame, nil
}
