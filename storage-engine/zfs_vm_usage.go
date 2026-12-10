package storage

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type VMVolumeStorageObservation struct {
	AllocatedBytes       *uint64
	SnapshotDependencies DiskSnapshotDependencies
}

// ObserveVMVolumeStorage joins usage and dependencies to the verified volume.
// Unknown or mismatched volumes are omitted from the inventory.
func ObserveVMVolumeStorage(ctx context.Context, expected map[string]VMVolumeRef) map[string]VMVolumeStorageObservation {
	if len(expected) == 0 {
		return nil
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
		return nil
	}
	zfs, err := exec.LookPath("zfs")
	if err != nil {
		return nil
	}
	output, err := runZFSQuery(probe, 2*time.Second, zfs, append(
		[]string{"list", "-Hp", "-d", "2", "-t", "volume,snapshot,bookmark", "-o",
			"name,type,guid,usedbydataset," + vmVolumeOwner + ",clones,userrefs"}, arguments...)...)
	if err != nil {
		return nil
	}
	return parseVMVolumeStorage(string(output), expected, names)
}

func parseVMVolumeStorage(output string, expected map[string]VMVolumeRef, poolGUIDs map[string]string) map[string]VMVolumeStorageObservation {
	usage := make(map[string]VMVolumeStorageObservation, len(expected))
	dependencies := make(map[string]DiskSnapshotDependencies)
	volumes := make(map[string]string, len(expected))
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			return nil
		}
		name := fields[0]
		switch fields[1] {
		case "volume":
			pool, _, found := strings.Cut(name, "/")
			id := fields[4]
			ref, known := expected[id]
			if !known || !found || !ValidVMVolumeDataset(name, id) ||
				ref != (VMVolumeRef{PoolGUID: poolGUIDs[pool], VolumeGUID: fields[2]}) {
				continue
			}
			volumes[id] = name
			observation := VMVolumeStorageObservation{}
			if bytes, err := strconv.ParseUint(fields[3], 10, 64); err == nil {
				observation.AllocatedBytes = &bytes
			}
			usage[id] = observation
		case "snapshot", "bookmark":
			separator := "@"
			if fields[1] == "bookmark" {
				separator = "#"
			}
			dataset, _, found := strings.Cut(name, separator)
			if !found {
				return nil
			}
			_, volume, _ := strings.Cut(dataset, "/")
			id, named := strings.CutPrefix(volume, "bbhyper-vm-")
			if _, known := expected[id]; !named || !known || !ValidVMVolumeDataset(dataset, id) {
				continue
			}
			counts := dependencies[dataset]
			if fields[1] == "bookmark" {
				counts.Bookmarks++
			} else {
				counts.Snapshots++
				if fields[5] != "-" {
					counts.WithClones++
				}
				if holds, err := strconv.ParseUint(fields[6], 10, 64); err != nil {
					return nil
				} else if holds != 0 {
					counts.WithHolds++
				}
			}
			dependencies[dataset] = counts
		default:
			return nil
		}
	}
	for id, name := range volumes {
		observation := usage[id]
		observation.SnapshotDependencies = dependencies[name]
		usage[id] = observation
	}
	return usage
}
