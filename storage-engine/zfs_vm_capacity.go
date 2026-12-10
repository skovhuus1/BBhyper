package storage

import (
	"context"
	"math"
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
	capacity := zfsVMVolumeSpace(ctx, names)
	placement, backings := observeZFSVMTopology(ctx, names)
	inventory.Pools = slices.Clone(inventory.Pools)
	for i := range inventory.Pools {
		pool := &inventory.Pools[i]
		pool.BackingDisks = backings[pool.Name]
		if space, eligible := capacity[pool.Name]; eligible && pool.Health == "ONLINE" && ValidZFSGUID(pool.GUID) {
			pool.VMVolumeAvailableBytes = &space.available
			pool.VMVolumeCapacityBytes = &space.capacity
			pool.VMPlacement = placement[pool.Name]
		}
	}
	return inventory
}

type zfsVolumeSpace struct {
	available uint64
	capacity  uint64
}

func zfsVMVolumeSpace(ctx context.Context, names []string) map[string]zfsVolumeSpace {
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
	datasets, err := runZFSQuery(ctx, 3*time.Second, zfs, append([]string{"list", "-Hp", "-d", "0", "-t", "filesystem", "-o", "name,available,used,readonly"}, names...)...)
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
	spaces := make(map[string]zfsVolumeSpace, len(readWrite))
	for line := range strings.SplitSeq(strings.TrimSpace(string(datasets)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || !readWrite[fields[0]] || fields[3] != "off" {
			continue
		}
		available, availableErr := strconv.ParseUint(fields[1], 10, 64)
		used, usedErr := strconv.ParseUint(fields[2], 10, 64)
		if availableErr == nil && usedErr == nil && used <= math.MaxUint64-available {
			spaces[fields[0]] = zfsVolumeSpace{available: available, capacity: used + available}
		}
	}
	return spaces
}
