package compute

import (
	"encoding/hex"
	"errors"
	"strings"
)

const (
	BackupTrackingUnsupported  = "unsupported"
	BackupTrackingUnconfigured = "unconfigured"
	BackupTrackingActive       = "tracking"
	BackupTrackingNeedsFull    = "needs_full"
	BackupTrackingPartial      = "partial"
	BackupTrackingFullCopy     = "full_copy"
	BackupTrackingUnavailable  = "unavailable"
)

type BackupTrackingReport struct {
	VMID                  string                   `json:"vmId"`
	State                 string                   `json:"state"`
	ResetRevision         string                   `json:"resetRevision,omitempty"`
	ConfigurationRevision string                   `json:"configurationRevision,omitempty"`
	DataDisks             []DataDiskBackupTracking `json:"dataDisks,omitempty"`
}

type DataDiskBackupTracking struct {
	DiskID        string `json:"diskId"`
	State         string `json:"state"`
	ResetRevision string `json:"resetRevision,omitempty"`
}

func backupTrackingReport(vm Definition, state string) BackupTrackingReport {
	report := BackupTrackingReport{VMID: vm.ID, State: state, ConfigurationRevision: vm.Revision()}
	for _, disk := range vm.DataDisks {
		if disk != (VMDataDisk{}) {
			report.DataDisks = append(report.DataDisks, DataDiskBackupTracking{
				DiskID: disk.ID, State: BackupTrackingUnavailable,
			})
		}
	}
	return report
}

func (r BackupTrackingReport) Valid(vm string) bool {
	if !ValidID(vm) || r.VMID != vm || r.ConfigurationRevision != "" && !validBackupTrackingRevision(r.ConfigurationRevision) ||
		len(r.DataDisks) > len(VMDataDisks{}) || len(r.DataDisks) != 0 && r.ConfigurationRevision == "" {
		return false
	}
	seen := make(map[string]bool, len(r.DataDisks))
	for _, disk := range r.DataDisks {
		if !ValidID(disk.DiskID) || disk.DiskID == vm || seen[disk.DiskID] ||
			!validDataTrackingState(disk.State) || !validResetRevision(disk.State, disk.ResetRevision) {
			return false
		}
		seen[disk.DiskID] = true
	}
	switch r.State {
	case BackupTrackingUnsupported, BackupTrackingUnavailable, BackupTrackingUnconfigured, BackupTrackingActive, BackupTrackingNeedsFull, BackupTrackingPartial:
		return validResetRevision(r.State, r.ResetRevision)
	}
	return false
}

func validResetRevision(state, revision string) bool {
	if revision == "" {
		return true
	}
	switch state {
	case BackupTrackingActive, BackupTrackingNeedsFull, BackupTrackingPartial:
		return validBackupTrackingRevision(revision)
	default:
		return false
	}
}

func validDataTrackingState(state string) bool {
	switch state {
	case BackupTrackingUnconfigured, BackupTrackingActive, BackupTrackingNeedsFull, BackupTrackingPartial,
		BackupTrackingFullCopy, BackupTrackingUnavailable:
		return true
	default:
		return false
	}
}

var ErrBackupTrackingChanged = errors.New("the VM disk backup tracking changed")
var ErrBackupTrackingUnsupported = errors.New("the VM disk does not support backup tracking reset")

type BackupTrackingReset struct {
	Revision  string `json:"revision"`
	Confirmed bool   `json:"confirmed"`
	DiskID    string `json:"diskId,omitempty"`
}

func (r BackupTrackingReset) Valid(vm string) bool {
	return ValidID(vm) && r.Confirmed && validBackupTrackingRevision(r.Revision) &&
		(r.DiskID == "" || ValidID(r.DiskID) && r.DiskID != vm)
}

func (r BackupTrackingReport) ConfirmsReset(vm, diskID string) bool {
	if !r.Valid(vm) {
		return false
	}
	if diskID == "" {
		return r.State == BackupTrackingUnconfigured
	}
	for _, disk := range r.DataDisks {
		if disk.DiskID == diskID {
			return disk.State == BackupTrackingUnconfigured
		}
	}
	return false
}

type BackupTrackingResetResult struct {
	Report    *BackupTrackingReport `json:"report,omitempty"`
	ErrorCode string                `json:"errorCode,omitempty"`
}

func (result BackupTrackingResetResult) Valid(vm, diskID string) bool {
	if result.Report != nil {
		return result.ErrorCode == "" && result.Report.ConfirmsReset(vm, diskID)
	}
	switch result.ErrorCode {
	case "vm_not_found", "vm_backup_tracking_changed", "vm_backup_tracking_unsupported", "vm_backup_tracking_busy":
		return true
	default:
		return false
	}
}

func validBackupTrackingRevision(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func managedBackupBitmap(name string) bool {
	suffix, ok := strings.CutPrefix(name, "bbh-cbt-")
	if !ok {
		return false
	}
	namespace, id, ok := strings.Cut(suffix, "-")
	if !ok || len(namespace) != 16 || !ValidID(id) {
		return false
	}
	_, err := hex.DecodeString(namespace)
	return err == nil
}

type runtimeDiskBitmap struct {
	Name         string `json:"name"`
	Recording    bool   `json:"recording"`
	Persistent   bool   `json:"persistent"`
	Inconsistent bool   `json:"inconsistent"`
	Busy         bool   `json:"busy"`
	Granularity  uint64 `json:"granularity"`
}
