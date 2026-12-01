//go:build !linux

package container

import (
	"context"
	"os"
	"os/exec"
)

func rootOwned(os.FileInfo) bool { return false }

func taskCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

func withOfflineLock(string, func() error) error { return ErrUnavailable }

func syncFilesystem(string) error { return ErrUnavailable }

func allowGuestTraversal(string, int) error { return ErrUnavailable }
