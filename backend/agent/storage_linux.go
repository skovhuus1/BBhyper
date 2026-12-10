//go:build linux

package agent

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func directoryWritable(path string) bool {
	return unix.Access(path, unix.W_OK|unix.X_OK) == nil
}

func diskUsage(path string) (used, total *int64) {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil || stats.Bsize <= 0 || stats.Bfree > stats.Blocks {
		return nil, nil
	}
	return sizeBytes(stats.Blocks-stats.Bfree, uint64(stats.Bsize)), sizeBytes(stats.Blocks, uint64(stats.Bsize))
}

func vmHostStorage(stateRoot string) *VMHostStorage {
	// DynamicUser VM services store their data inside the private directory.
	// On a fresh host systemd has not created it yet.
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(filepath.Join(stateRoot, "private"), flags, 0)
	if errors.Is(err, unix.ENOENT) {
		fd, err = unix.Open(stateRoot, flags, 0)
	}
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	var stats unix.Statfs_t
	if unix.Fstatfs(fd, &stats) != nil || stats.Frsize <= 0 ||
		stats.Bavail > stats.Bfree || stats.Bfree > stats.Blocks {
		return nil
	}
	unit := uint64(stats.Frsize)
	capacity := sizeBytes(stats.Blocks, unit)
	if capacity == nil || *capacity == 0 {
		return nil
	}
	return &VMHostStorage{
		CapacityBytes: *capacity,
		UsedBytes:     int64((stats.Blocks - stats.Bfree) * unit),
		FreeBytes:     int64(stats.Bavail * unit),
	}
}
