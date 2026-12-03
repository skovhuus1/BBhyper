//go:build linux

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const multipathSysBlock = "/sys/class/block"

type multipathDaemonMap struct {
	WWID   string `json:"uuid"`
	Device string `json:"sysfs"`
	DM     string `json:"dm_st"`
	Groups []struct {
		Number uint32 `json:"group"`
		Paths  []struct {
			Name    string `json:"dev"`
			Number  string `json:"dev_t"`
			DM      string `json:"dm_st"`
			Device  string `json:"dev_st"`
			Checker string `json:"chk_st"`
		} `json:"paths"`
	} `json:"path_groups"`
}

func ObserveMultipath(ctx context.Context) MultipathInventory {
	tool, _ := exec.LookPath("multipathd")
	return observeMultipath(ctx, multipathSysBlock, readBlockValue("/proc/sys/kernel/random/boot_id"), tool)
}

func ChangeMultipathPath(ctx context.Context, change MultipathPathChange) (MultipathPathResult, error) {
	tool, err := exec.LookPath("multipathd")
	if err != nil {
		return MultipathPathResult{}, ErrMultipathUnavailable
	}
	boot := readBlockValue("/proc/sys/kernel/random/boot_id")
	observe := func(ctx context.Context) MultipathInventory {
		return observeMultipath(ctx, multipathSysBlock, boot, tool)
	}
	send := func(ctx context.Context, command string) error {
		_, err := runMultipathQuery(ctx, tool, command)
		return err
	}
	return applyMultipathChange(ctx, change, observe, send)
}

func observeMultipath(ctx context.Context, base, boot, tool string) MultipathInventory {
	inventory, err := scanMultipath(base)
	if err != nil {
		return MultipathInventory{State: "unavailable"}
	}
	if tool == "" {
		if len(inventory.Maps) == 0 {
			inventory.State = "unsupported"
		}
		return inventory
	}
	data, err := runMultipathQuery(ctx, tool, "show maps json")
	if err != nil || mergeMultipath(&inventory, base, boot, data) != nil {
		if len(inventory.Maps) == 0 {
			inventory.State = "unavailable"
		}
		return inventory
	}
	inventory.State = "available"
	if !inventory.Valid() {
		return MultipathInventory{State: "unavailable"}
	}
	return inventory
}

func runMultipathQuery(ctx context.Context, path, command string) ([]byte, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, path, "-k"+command)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func scanMultipath(base string) (MultipathInventory, error) {
	inventory := MultipathInventory{State: "kernel_only"}
	entries, err := os.ReadDir(base)
	if err != nil {
		return inventory, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !mapKernelName.MatchString(name) {
			continue
		}
		block := filepath.Join(base, name)
		wwid, ok := strings.CutPrefix(readBlockValue(filepath.Join(block, "dm", "uuid")), "mpath-")
		if !ok {
			continue
		}
		if !multipathWWID.MatchString(wwid) {
			return inventory, ErrMultipathUnavailable
		}
		sectors, err := strconv.ParseUint(readBlockValue(filepath.Join(block, "size")), 10, 55)
		if err != nil || sectors == 0 {
			return inventory, ErrMultipathUnavailable
		}
		alias := readBlockValue(filepath.Join(block, "dm", "name"))
		if !validMultipathLabel(alias) {
			alias = wwid
		}
		suspended := readBlockValue(filepath.Join(block, "dm", "suspended"))
		if suspended != "0" && suspended != "1" {
			return inventory, ErrMultipathUnavailable
		}
		lun := MultipathLUN{WWID: wwid, Name: alias, Device: name, SizeBytes: sectors << 9,
			Suspended: suspended == "1", Paths: make([]MultipathPath, 0)}
		paths, err := os.ReadDir(filepath.Join(block, "slaves"))
		if err != nil {
			return inventory, err
		}
		for _, path := range paths {
			name := path.Name()
			if !blockName.MatchString(name) {
				continue
			}
			device := filepath.Join(base, name)
			number := readBlockValue(filepath.Join(device, "dev"))
			if !blockNumber.MatchString(number) {
				continue
			}
			state := multipathDeviceState(readBlockValue(filepath.Join(device, "device", "state")))
			lun.Paths = append(lun.Paths, MultipathPath{Name: name, Number: number, DMState: "unknown", Checker: "unknown", DeviceState: state})
		}
		inventory.Maps = append(inventory.Maps, lun)
	}
	slices.SortFunc(inventory.Maps, func(a, b MultipathLUN) int { return strings.Compare(a.WWID, b.WWID) })
	if !inventory.Valid() {
		return inventory, ErrMultipathUnavailable
	}
	return inventory, nil
}

func mergeMultipath(inventory *MultipathInventory, base, boot string, data []byte) error {
	var daemon struct {
		Major *uint                `json:"major_version"`
		Maps  []multipathDaemonMap `json:"maps"`
	}
	if err := json.Unmarshal(data, &daemon); err != nil || daemon.Major == nil || *daemon.Major != 0 || daemon.Maps == nil {
		return ErrMultipathUnavailable
	}
	maps := make(map[string]multipathDaemonMap, len(daemon.Maps))
	for _, lun := range daemon.Maps {
		if !mapKernelName.MatchString(lun.Device) {
			continue
		}
		if _, exists := maps[lun.Device]; exists {
			return ErrMultipathUnavailable
		}
		maps[lun.Device] = lun
	}
	for i := range inventory.Maps {
		lun := &inventory.Maps[i]
		observed, ok := maps[lun.Device]
		if !ok || observed.WWID != lun.WWID || (observed.DM != "active" && observed.DM != "suspend") ||
			(lun.Suspended != (observed.DM == "suspend")) {
			continue
		}
		lun.Managed = true
		byName := make(map[string]*MultipathPath, len(lun.Paths))
		for i := range lun.Paths {
			byName[lun.Paths[i].Name] = &lun.Paths[i]
		}
		seen := make(map[string]bool, len(lun.Paths))
		for _, group := range observed.Groups {
			for _, entry := range group.Paths {
				path := byName[entry.Name]
				if path == nil || entry.Number != path.Number || seen[entry.Name] {
					continue
				}
				seen[entry.Name] = true
				path.Group = group.Number
				if entry.DM == "active" || entry.DM == "failed" {
					path.DMState = entry.DM
				}
				if path.DeviceState == "unknown" {
					path.DeviceState = multipathDeviceState(entry.Device)
				}
				path.Checker = multipathPathChecker(filepath.Join(base, path.Name, "device"), entry.Checker)
				path.Revision = multipathRevision(base, boot, *lun, *path)
			}
		}
	}
	return nil
}

func multipathRevision(base, boot string, lun MultipathLUN, path MultipathPath) string {
	if !operationID.MatchString(boot) {
		return ""
	}
	mapDirectory := filepath.Join(base, lun.Device)
	pathDirectory := filepath.Join(base, path.Name)
	mapSequence := readBlockValue(filepath.Join(mapDirectory, "diskseq"))
	pathSequence := readBlockValue(filepath.Join(pathDirectory, "diskseq"))
	if !blockSequence.MatchString(mapSequence) || !blockSequence.MatchString(pathSequence) ||
		readBlockValue(filepath.Join(mapDirectory, "dm", "uuid")) != "mpath-"+lun.WWID ||
		readBlockValue(filepath.Join(pathDirectory, "dev")) != path.Number {
		return ""
	}
	slave, err := filepath.EvalSymlinks(filepath.Join(mapDirectory, "slaves", path.Name))
	device, resolve := filepath.EvalSymlinks(pathDirectory)
	if err != nil || resolve != nil || device != slave {
		return ""
	}
	identity := strings.Join([]string{boot, lun.Device, lun.WWID, mapSequence, path.Name, path.Number, pathSequence}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func multipathDeviceState(value string) string {
	switch value {
	case "running":
		return value
	case "offline", "transport-offline", "blocked", "quiesce", "cancel", "deleted":
		return "offline"
	default:
		return "unknown"
	}
}

func multipathChecker(value string) string {
	switch value {
	case "ready", "faulty", "delayed":
		return value
	case "ghost":
		return "standby"
	case "i/o pending":
		return "checking"
	case "i/o timeout":
		return "timeout"
	case "shaky":
		return "unstable"
	default:
		return "unknown"
	}
}

func multipathPathChecker(device, value string) string {
	checker := multipathChecker(value)
	if readBlockValue(filepath.Join(device, "dh_state")) != "alua" {
		return checker
	}
	switch readBlockValue(filepath.Join(device, "access_state")) {
	case "active/optimized", "active/non-optimized":
		return checker
	case "standby":
		if checker == "ready" {
			return "standby"
		}
		return checker
	case "unavailable", "offline":
		return "faulty"
	case "transitioning":
		return "checking"
	default:
		return "unknown"
	}
}

func readBlockValue(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

// IsMultipathMember identifies paths behind a multipath LUN. Physical disk
// inventory shows the LUN in the SAN view instead of treating its paths as disks.
func IsMultipathMember(block string) bool {
	if !blockName.MatchString(block) {
		return false
	}
	holders, err := os.ReadDir(filepath.Join(multipathSysBlock, block, "holders"))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	for _, entry := range holders {
		if mapKernelName.MatchString(entry.Name()) &&
			strings.HasPrefix(readBlockValue(filepath.Join(multipathSysBlock, entry.Name(), "dm", "uuid")), "mpath-") {
			return true
		}
	}
	return false
}
