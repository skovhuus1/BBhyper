package storage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type ZFSPool struct {
	Name                   string          `json:"name"`
	GUID                   string          `json:"guid,omitempty"`
	Health                 string          `json:"health"`
	SizeBytes              *uint64         `json:"sizeBytes,omitempty"`
	AllocatedBytes         *uint64         `json:"allocatedBytes,omitempty"`
	FreeBytes              *uint64         `json:"freeBytes,omitempty"`
	VMVolumeAvailableBytes *uint64         `json:"vmVolumeAvailableBytes,omitempty"`
	VMVolumeCapacityBytes  *uint64         `json:"vmVolumeCapacityBytes,omitempty"`
	VMPlacement            *ZFSVMPlacement `json:"vmPlacement,omitempty"`
	BackingDisks           []string        `json:"backingDisks,omitempty"`
}

type ZFSInventory struct {
	State          string    `json:"state"`
	Datasets       bool      `json:"datasets,omitempty"`
	DatasetChanges bool      `json:"datasetChanges,omitempty"`
	Scrub          bool      `json:"scrub,omitempty"`
	PoolCreation   bool      `json:"poolCreation,omitempty"`
	VMPolicies     bool      `json:"vmPolicies,omitempty"`
	Pools          []ZFSPool `json:"pools,omitempty"`
}

var (
	zfsPoolName   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9 ._:-]{0,254}$`)
	zfsPoolHealth = regexp.MustCompile(`^[A-Z_]{1,32}$`)
	errZFSOutput  = errors.New("invalid OpenZFS pool inventory")
)

func (i ZFSInventory) Valid() bool {
	if (i.DatasetChanges || i.Scrub || i.PoolCreation || i.VMPolicies) && !i.Datasets {
		return false
	}
	switch i.State {
	case "unsupported", "unavailable":
		return len(i.Pools) == 0 && !i.Datasets
	case "available":
	default:
		return false
	}
	names := make(map[string]bool, len(i.Pools))
	ids := make(map[string]bool, len(i.Pools))
	for _, p := range i.Pools {
		if !zfsPoolName.MatchString(p.Name) || !zfsPoolHealth.MatchString(p.Health) || names[p.Name] || !ValidBackingDisks(p.BackingDisks) {
			return false
		}
		if p.VMVolumeAvailableBytes != nil && (!i.Datasets || p.GUID == "" || p.Health != "ONLINE") {
			return false
		}
		if p.VMVolumeCapacityBytes != nil && (p.VMVolumeAvailableBytes == nil || *p.VMVolumeCapacityBytes < *p.VMVolumeAvailableBytes) {
			return false
		}
		if p.VMPlacement != nil && (!i.VMPolicies || p.VMVolumeAvailableBytes == nil || p.VMPlacement.VdevFailures > MaxVdevFailures) {
			return false
		}
		names[p.Name] = true
		if p.GUID != "" {
			if !ValidZFSGUID(p.GUID) || ids[p.GUID] {
				return false
			}
			ids[p.GUID] = true
		}
	}
	return true
}

func ValidZFSGUID(value string) bool {
	id, err := strconv.ParseUint(value, 10, 64)
	return err == nil && id != 0 && value == strconv.FormatUint(id, 10)
}

// ObserveZFS reports pools known to the running kernel without importing or modifying them.
func ObserveZFS(ctx context.Context) ZFSInventory {
	if runtime.GOOS != "linux" {
		return ZFSInventory{State: "unsupported"}
	}
	device, err := os.Stat("/dev/zfs")
	switch {
	case errors.Is(err, os.ErrNotExist), err == nil && device.Mode()&os.ModeCharDevice == 0:
		return ZFSInventory{State: "unsupported"}
	case err != nil:
		return ZFSInventory{State: "unavailable"}
	}
	tool, err := exec.LookPath("zpool")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return ZFSInventory{State: "unsupported"}
	case err != nil:
		return ZFSInventory{State: "unavailable"}
	}
	output, err := runZFSQuery(ctx, time.Second*2, tool, "list", "-Hp", "-o", "name,guid,health,size,allocated,free")
	if err != nil {
		return ZFSInventory{State: "unavailable"}
	}
	result, err := parseZFSPools(string(output))
	if err != nil {
		return ZFSInventory{State: "unavailable"}
	}
	_, err = exec.LookPath("zfs")
	result.Datasets = err == nil
	result.DatasetChanges = result.Datasets
	result.Scrub = result.Datasets
	result.PoolCreation = result.Datasets && zfsPoolCreateTools()
	return result
}

func runZFSQuery(ctx context.Context, timeout time.Duration, tool string, arguments ...string) ([]byte, error) {
	probe, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(probe, tool, arguments...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "TZ=UTC")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func parseZFSPools(output string) (ZFSInventory, error) {
	result := ZFSInventory{State: "available"}
	if output == "" {
		return result, nil
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		data := strings.Split(line, "\t")
		if len(data) != 6 {
			return ZFSInventory{}, errZFSOutput
		}
		pool := ZFSPool{Name: data[0], GUID: data[1], Health: data[2]}
		if pool.GUID == "0" || pool.GUID == "-" {
			pool.GUID = ""
		}
		var sizes [3]*uint64
		for i, raw := range data[3:] {
			if raw == "-" {
				continue
			}
			value, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				return ZFSInventory{}, errZFSOutput
			}
			sizes[i] = &value
		}
		pool.SizeBytes, pool.AllocatedBytes, pool.FreeBytes = sizes[0], sizes[1], sizes[2]
		result.Pools = append(result.Pools, pool)
	}
	if !result.Valid() {
		return ZFSInventory{}, errZFSOutput
	}
	return result, nil
}
