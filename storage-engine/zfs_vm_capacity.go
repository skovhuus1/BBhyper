package storage

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WithVMVolumeCapacity adds placement information gathered from the running
// pool and its root dataset after the node confirms its disk broker is available.
func WithVMVolumeCapacity(ctx context.Context, inventory ZFSInventory) ZFSInventory {
	if inventory.State != "available" || !inventory.Datasets {
		return inventory
	}
	inventory.VMPolicies = true
	var names []string
	for _, pool := range inventory.Pools {
		if ValidZFSGUID(pool.GUID) && pool.Health == "ONLINE" && zfsPoolName.MatchString(pool.Name) {
			names = append(names, pool.Name)
		}
	}
	if len(names) == 0 {
		return inventory
	}
	capacity := zfsVMVolumeCapacity(ctx, names)
	placement := observeZFSVMPlacement(ctx, names)
	inventory.Pools = slices.Clone(inventory.Pools)
	for i := range inventory.Pools {
		pool := &inventory.Pools[i]
		if available, eligible := capacity[pool.Name]; eligible && pool.Health == "ONLINE" && ValidZFSGUID(pool.GUID) {
			pool.VMVolumeAvailableBytes = &available
			pool.VMPlacement = placement[pool.Name]
		}
	}
	return inventory
}

func zfsVMVolumeCapacity(ctx context.Context, names []string) map[string]uint64 {
	zpool, err := exec.LookPath("zpool")
	if err != nil {
		return nil
	}
	zfs, err := exec.LookPath("zfs")
	if err != nil {
		return nil
	}
	pools, err := runZFSQuery(ctx, 3*time.Second, zpool, append([]string{"get", "-Hp", "-o", "name,value", "readonly"}, names...)...)
	if err != nil {
		return nil
	}
	datasets, err := runZFSQuery(ctx, 3*time.Second, zfs, append([]string{"list", "-Hp", "-d", "0", "-t", "filesystem", "-o", "name,available,readonly"}, names...)...)
	if err != nil {
		return nil
	}
	readWrite := make(map[string]bool, len(names))
	for line := range strings.SplitSeq(strings.TrimSpace(string(pools)), "\n") {
		name, value, ok := strings.Cut(line, "\t")
		if ok && value == "off" {
			readWrite[name] = true
		}
	}
	available := make(map[string]uint64, len(readWrite))
	for line := range strings.SplitSeq(strings.TrimSpace(string(datasets)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) == 3 && readWrite[fields[0]] && fields[2] == "off" {
			if bytes, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				available[fields[0]] = bytes
			}
		}
	}
	return available
}
