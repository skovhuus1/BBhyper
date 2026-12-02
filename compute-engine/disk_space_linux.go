package compute

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func diskAvailableBytes(directory string) (uint64, error) {
	var stats unix.Statfs_t
	if err := unix.Statfs(directory, &stats); err != nil {
		return 0, err
	}
	blockSize := stats.Frsize
	if blockSize <= 0 {
		blockSize = stats.Bsize
	}
	if blockSize <= 0 || stats.Bavail > stats.Blocks || stats.Bavail > math.MaxUint64/uint64(blockSize) {
		return 0, errors.New("invalid available disk space")
	}
	return stats.Bavail * uint64(blockSize), nil
}

func allocatedDiskBytes(info os.FileInfo) *int64 {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Blocks < 0 || stat.Blocks > math.MaxInt64/512 {
		return nil
	}
	bytes := stat.Blocks * 512
	return &bytes
}

// Probe the same filesystem as the managed disk without altering guest data.
func diskSupportsDiscard(disk string) bool {
	info, err := os.Lstat(disk)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	diskStat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	probe, err := os.CreateTemp(filepath.Dir(disk), ".discard-*")
	if err != nil {
		return false
	}
	defer probe.Close()
	if err := os.Remove(probe.Name()); err != nil {
		return false
	}
	fd := int(probe.Fd())
	var before, after unix.Stat_t
	const length = 64 << 10
	return unix.Fstat(fd, &before) == nil && before.Dev == diskStat.Dev &&
		unix.Fallocate(fd, 0, 0, length) == nil &&
		unix.Fstat(fd, &before) == nil && before.Blocks > 0 &&
		unix.Fallocate(fd, unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, 0, length) == nil &&
		unix.Fstat(fd, &after) == nil && after.Blocks < before.Blocks && after.Size == before.Size
}
