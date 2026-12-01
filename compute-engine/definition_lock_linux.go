//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Native service startup takes a shared lock while loading its definition.
// Offline updates use the same local directory inode for the exclusive lock.
func WithDefinitionLock(ctx context.Context, dir string, exclusive bool, work func() error) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer handle.Close()
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(handle.Fd()), mode|unix.LOCK_NB)
		if err == nil {
			return work()
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
