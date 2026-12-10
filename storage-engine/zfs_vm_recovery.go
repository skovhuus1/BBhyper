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
	VMID            string
	MigrationRecord bool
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
	pools := make(map[string]recoveryPool, len(inventory.Pools))
	var roots []string
	for _, pool := range inventory.Pools {
		if pool.GUID != "" {
			pools[pool.Name] = recoveryPool{guid: pool.GUID}
			roots = append(roots, pool.Name)
		}
	}
	if len(roots) == 0 {
		return nil, "available"
	}
	zpool, err := exec.LookPath("zpool")
	if err != nil {
		return nil, "unavailable"
	}
	access, err := runZFSQuery(ctx, 3*time.Second, zpool, append(
		[]string{"get", "-Hp", "-o", "name,value", "readonly"}, roots...)...)
	if err != nil || readRecoveryPoolAccess(string(access), pools) != nil {
		return nil, "unavailable"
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

// ReadVMRecoverySnapshots confirms the original volume can be used without a
// separate clone origin. It reports the existing snapshots without changing them.
func ReadVMRecoverySnapshots(ctx context.Context, vmID string, ref VMVolumeRef) (map[string]string, error) {
	if !ref.Valid() {
		return nil, ErrVMVolumeChanged
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return nil, err
	}
	if _, err := target.read(ctx, ref.VolumeGUID); err != nil {
		return nil, err
	}
	origin, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "value", "origin", target.name)
	if err != nil || strings.TrimSpace(string(origin)) != "-" {
		return nil, ErrVMVolumeChanged
	}
	snapshots, err := target.copySnapshotGUIDs(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := target.read(ctx, ref.VolumeGUID); err != nil {
		return nil, err
	}
	return snapshots, nil
}

type recoveryPool struct {
	guid     string
	readOnly bool
}

func readRecoveryPoolAccess(output string, pools map[string]recoveryPool) error {
	seen := make(map[string]bool, len(pools))
	for line := range strings.SplitSeq(strings.TrimSpace(output), "\n") {
		name, value, ok := strings.Cut(line, "\t")
		pool, found := pools[name]
		if !ok || !found || seen[name] || (value != "on" && value != "off") {
			return errZFSOutput
		}
		seen[name] = true
		pool.readOnly = value == "on"
		pools[name] = pool
	}
	if len(seen) != len(pools) {
		return errZFSOutput
	}
	return nil
}

func parseVMRecoveryVolumes(output string, pools map[string]recoveryPool) ([]RecoveryVMVolume, error) {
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
		entry := pools[pool]
		ref := VMVolumeRef{PoolGUID: entry.guid, VolumeGUID: fields[1]}
		if !found || !ref.Valid() || !ValidVMVolumeDataset(dataset, owner) {
			continue
		}
		size, err := strconv.ParseUint(fields[2], 10, 64)
		allocated, allocationErr := strconv.ParseUint(fields[3], 10, 64)
		if err != nil || allocationErr != nil || !ValidVMVolumeSize(size) ||
			(fields[4] != "on" && fields[4] != "off") {
			return nil, errZFSOutput
		}
		// The copy property persists on a completed move. Preserve both
		// candidates for inspection if the local VM definition is missing.
		candidates = append(candidates, RecoveryVMVolume{
			VMID: owner, MigrationRecord: fields[6] != "-" || fields[7] != "-",
			VMVolume: VMVolume{Ref: ref, Dataset: dataset, SizeBytes: size, AllocatedBytes: allocated,
				ReadOnly: entry.readOnly || fields[4] == "on"},
		})
	}
	return candidates, nil
}
