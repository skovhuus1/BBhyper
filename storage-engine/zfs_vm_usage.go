package storage

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ObserveVMVolumeAllocation reads usage in one OpenZFS listing. Unknown or
// mismatched volumes are omitted so the inventory never reports them as empty.
func ObserveVMVolumeAllocation(ctx context.Context, expected map[string]VMVolumeRef) map[string]uint64 {
	usage := make(map[string]uint64, len(expected))
	if len(expected) == 0 {
		return usage
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pools := ObserveZFS(probe)
	selected := make(map[string]bool)
	for _, ref := range expected {
		selected[ref.PoolGUID] = true
	}
	names := make(map[string]string)
	var arguments []string
	for _, pool := range pools.Pools {
		if selected[pool.GUID] {
			names[pool.Name] = pool.GUID
			arguments = append(arguments, pool.Name)
		}
	}
	if len(arguments) == 0 || !pools.Datasets {
		return usage
	}
	zfs, err := exec.LookPath("zfs")
	if err != nil {
		return usage
	}
	output, err := runZFSQuery(probe, 2*time.Second, zfs, append(
		[]string{"list", "-Hp", "-d", "1", "-t", "volume", "-o", "name,guid,usedbydataset," + vmVolumeOwner}, arguments...)...)
	if err != nil {
		return usage
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(output), "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			continue
		}
		pool, _, found := strings.Cut(fields[0], "/")
		id := fields[3]
		if !found || !ValidVMVolumeDataset(fields[0], id) ||
			expected[id] != (VMVolumeRef{PoolGUID: names[pool], VolumeGUID: fields[1]}) {
			continue
		}
		if bytes, err := strconv.ParseUint(fields[2], 10, 64); err == nil {
			usage[id] = bytes
		}
	}
	return usage
}
