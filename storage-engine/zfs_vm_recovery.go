package storage

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// RecoveryVMVolume describes a managed system volume on an imported pool.
// Listing does not open the volume device, change a property or import a pool.
type RecoveryVMVolume struct {
	VMID string
	VMVolume
}

func ObserveVMRecoveryVolumes(ctx context.Context) ([]RecoveryVMVolume, string) {
	inventory := ObserveZFS(ctx)
	if inventory.State != "available" {
		return nil, inventory.State
	}
	if !inventory.Datasets {
		return nil, "unavailable"
	}
	pools := make(map[string]string, len(inventory.Pools))
	var roots []string
	for _, pool := range inventory.Pools {
		if pool.GUID != "" {
			pools[pool.Name] = pool.GUID
			roots = append(roots, pool.Name)
		}
	}
	if len(roots) == 0 {
		return nil, "available"
	}
	zfs, err := exec.LookPath("zfs")
	if err != nil {
		return nil, "unavailable"
	}
	fields := "name,guid,volsize,usedbydataset,readonly," + vmVolumeOwner + "," + vmVolumeCopyOwner + "," + vmVolumeRetirement
	output, err := runZFSQuery(ctx, 3*time.Second, zfs, append(
		[]string{"list", "-Hp", "-d", "1", "-t", "volume", "-o", fields}, roots...)...)
	if err != nil {
		return nil, "unavailable"
	}
	candidates, err := parseVMRecoveryVolumes(string(output), pools)
	if err != nil {
		return nil, "unavailable"
	}
	return candidates, "available"
}

func parseVMRecoveryVolumes(output string, pools map[string]string) ([]RecoveryVMVolume, error) {
	var candidates []RecoveryVMVolume
	for line := range strings.SplitSeq(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 8 {
			return nil, errZFSOutput
		}
		dataset, owner := fields[0], fields[5]
		pool, _, found := strings.Cut(dataset, "/")
		ref := VMVolumeRef{PoolGUID: pools[pool], VolumeGUID: fields[1]}
		if !found || !ref.Valid() || !ValidVMVolumeDataset(dataset, owner) ||
			fields[6] != "-" || fields[7] != "-" {
			continue
		}
		size, err := strconv.ParseUint(fields[2], 10, 64)
		allocated, allocationErr := strconv.ParseUint(fields[3], 10, 64)
		if err != nil || allocationErr != nil || !validVMVolumeSize(size) ||
			(fields[4] != "on" && fields[4] != "off") {
			return nil, errZFSOutput
		}
		candidates = append(candidates, RecoveryVMVolume{VMID: owner, VMVolume: VMVolume{
			Ref: ref, Dataset: dataset, SizeBytes: size, AllocatedBytes: allocated, ReadOnly: fields[4] == "on",
		}})
	}
	return candidates, nil
}
