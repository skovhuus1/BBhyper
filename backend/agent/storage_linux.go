//go:build linux

package agent

import "golang.org/x/sys/unix"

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
