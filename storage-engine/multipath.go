package storage

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	ErrMultipathUnavailable = errors.New("device-mapper multipath is unavailable")
	ErrMultipathChanged     = errors.New("the multipath LUN or connection changed")
	ErrMultipathLastPath    = errors.New("the LUN has no other verified usable path")
	ErrMultipathPathOffline = errors.New("the transport path is offline")
	ErrMultipathUnconfirmed = errors.New("the path change could not be verified")

	multipathWWID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:+-]{0,255}$`)
	mapKernelName = regexp.MustCompile(`^dm-[0-9]{1,10}$`)
	blockName     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	blockNumber   = regexp.MustCompile(`^[0-9]{1,10}:[0-9]{1,10}$`)
	blockSequence = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	pathRevision  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type MultipathInventory struct {
	State string         `json:"state"`
	Maps  []MultipathLUN `json:"maps,omitempty"`
}

type MultipathLUN struct {
	WWID      string          `json:"wwid"`
	Name      string          `json:"name"`
	Device    string          `json:"device"`
	SizeBytes uint64          `json:"sizeBytes"`
	Suspended bool            `json:"suspended"`
	Managed   bool            `json:"managed"`
	Paths     []MultipathPath `json:"paths"`
}

type MultipathPath struct {
	Name        string `json:"name"`
	Number      string `json:"number"`
	Revision    string `json:"revision,omitempty"`
	Group       uint32 `json:"group,omitempty"`
	DMState     string `json:"dmState"`
	DeviceState string `json:"deviceState"`
	Checker     string `json:"checker"`
}

func (path MultipathPath) Usable() bool {
	return path.DMState == "active" && path.DeviceState == "running" && path.Checker == "ready"
}

func (inventory MultipathInventory) Valid() bool {
	switch inventory.State {
	case "unsupported", "unavailable":
		return len(inventory.Maps) == 0
	case "available", "kernel_only":
	default:
		return false
	}
	wwids := make(map[string]bool, len(inventory.Maps))
	devices := make(map[string]bool, len(inventory.Maps))
	for _, lun := range inventory.Maps {
		if !multipathWWID.MatchString(lun.WWID) || !validMultipathLabel(lun.Name) || !mapKernelName.MatchString(lun.Device) ||
			lun.SizeBytes == 0 || wwids[lun.WWID] || devices[lun.Device] || (inventory.State != "available" && lun.Managed) {
			return false
		}
		wwids[lun.WWID], devices[lun.Device] = true, true
		names := make(map[string]bool, len(lun.Paths))
		numbers := make(map[string]bool, len(lun.Paths))
		for _, path := range lun.Paths {
			if !blockName.MatchString(path.Name) || !blockNumber.MatchString(path.Number) || names[path.Name] || numbers[path.Number] ||
				(path.Revision != "" && (!lun.Managed || !pathRevision.MatchString(path.Revision))) ||
				!slices.Contains([]string{"unknown", "running", "offline"}, path.DeviceState) ||
				!slices.Contains([]string{"unknown", "active", "failed"}, path.DMState) ||
				!slices.Contains([]string{"unknown", "ready", "faulty", "standby", "checking", "timeout", "unstable", "delayed"}, path.Checker) {
				return false
			}
			names[path.Name], numbers[path.Number] = true, true
		}
	}
	return true
}

func validMultipathLabel(value string) bool {
	return len(value) > 0 && len(value) <= 256 && strings.IndexFunc(value, unicode.IsControl) == -1
}

type MultipathPathChange struct {
	WWID     string `json:"wwid"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
}

func (change MultipathPathChange) Valid() bool {
	return multipathWWID.MatchString(change.WWID) && blockName.MatchString(change.Path) && pathRevision.MatchString(change.Revision) &&
		(change.Action == "fail" || change.Action == "reinstate")
}

type MultipathPathResult struct {
	MultipathPathChange
	DMState string `json:"dmState"`
}

func (result MultipathPathResult) Matches(change MultipathPathChange) bool {
	return change.Valid() && result.MultipathPathChange == change && result.DMState == change.resultState()
}

func (change MultipathPathChange) resultState() string {
	if change.Action == "fail" {
		return "failed"
	}
	return "active"
}

func (change MultipathPathChange) observed(path MultipathPath) bool {
	if change.Action == "fail" {
		return path.DMState == "failed"
	}
	return path.DMState == "active" && path.DeviceState == "running" &&
		(path.Checker == "ready" || path.Checker == "standby")
}

func findMultipathTarget(inventory MultipathInventory, change MultipathPathChange) (MultipathLUN, MultipathPath, error) {
	if inventory.State != "available" {
		return MultipathLUN{}, MultipathPath{}, ErrMultipathUnavailable
	}
	for _, lun := range inventory.Maps {
		if lun.WWID != change.WWID || !lun.Managed {
			continue
		}
		for _, path := range lun.Paths {
			if path.Name == change.Path && path.Revision == change.Revision {
				return lun, path, nil
			}
		}
		break
	}
	return MultipathLUN{}, MultipathPath{}, ErrMultipathChanged
}

// applyMultipathChange assumes that the agent serializes path operations. The
// revision binds the request to the boot and kernel devices, while live
// readiness is checked again for every new fail command.
func applyMultipathChange(ctx context.Context, change MultipathPathChange,
	observe func(context.Context) MultipathInventory, send func(context.Context, string) error,
) (MultipathPathResult, error) {
	var result MultipathPathResult
	if !change.Valid() {
		return result, ErrMultipathChanged
	}
	lun, path, err := findMultipathTarget(observe(ctx), change)
	if err != nil {
		return result, err
	}
	if lun.Suspended {
		return result, ErrMultipathUnavailable
	}
	target := change.resultState()
	if change.observed(path) {
		return MultipathPathResult{MultipathPathChange: change, DMState: target}, nil
	}
	if change.Action == "fail" {
		if !slices.ContainsFunc(lun.Paths, func(other MultipathPath) bool {
			return other.Name != path.Name && other.Revision != "" && other.Usable()
		}) {
			return result, ErrMultipathLastPath
		}
	} else if path.DeviceState != "running" {
		return result, ErrMultipathPathOffline
	}

	// A lost CLI reply does not tell us whether the state was changed. Verify
	// against multipathd and the kernel, and leave an uncertain job recoverable.
	_ = send(ctx, change.Action+" path "+path.Name)
	verify, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for verify.Err() == nil {
		_, current, err := findMultipathTarget(observe(verify), change)
		if err == nil && change.observed(current) {
			return MultipathPathResult{MultipathPathChange: change, DMState: target}, nil
		}
		if errors.Is(err, ErrMultipathChanged) {
			return result, err
		}
		select {
		case <-verify.Done():
		case <-ticker.C:
		}
	}
	return result, ErrMultipathUnconfirmed
}
