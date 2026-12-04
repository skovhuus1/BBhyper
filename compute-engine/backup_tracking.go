package compute

import (
	"encoding/hex"
	"errors"
)

const (
	BackupTrackingUnsupported  = "unsupported"
	BackupTrackingUnconfigured = "unconfigured"
	BackupTrackingActive       = "tracking"
	BackupTrackingNeedsFull    = "needs_full"
	BackupTrackingPartial      = "partial"
)

type BackupTrackingReport struct {
	VMID          string `json:"vmId"`
	State         string `json:"state"`
	ResetRevision string `json:"resetRevision,omitempty"`
}

func (r BackupTrackingReport) Valid(vm string) bool {
	if !ValidID(vm) || r.VMID != vm {
		return false
	}
	switch r.State {
	case BackupTrackingUnsupported, BackupTrackingUnconfigured:
		return r.ResetRevision == ""
	case BackupTrackingActive, BackupTrackingNeedsFull, BackupTrackingPartial:
		return r.ResetRevision == "" || validBackupTrackingRevision(r.ResetRevision)
	}
	return false
}

var ErrBackupTrackingChanged = errors.New("the VM system disk backup tracking changed")
var ErrBackupTrackingUnsupported = errors.New("the VM system disk does not support backup tracking reset")

type BackupTrackingReset struct {
	Revision  string `json:"revision"`
	Confirmed bool   `json:"confirmed"`
}

func (r BackupTrackingReset) Valid() bool {
	return r.Confirmed && validBackupTrackingRevision(r.Revision)
}

type BackupTrackingResetResult struct {
	Report    *BackupTrackingReport `json:"report,omitempty"`
	ErrorCode string                `json:"errorCode,omitempty"`
}

func (result BackupTrackingResetResult) Valid(vm string) bool {
	if result.Report != nil {
		return result.ErrorCode == "" && result.Report.Valid(vm) && result.Report.State == BackupTrackingUnconfigured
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

type runtimeDiskBitmap struct {
	Name         string `json:"name"`
	Recording    bool   `json:"recording"`
	Persistent   bool   `json:"persistent"`
	Inconsistent bool   `json:"inconsistent"`
	Granularity  uint64 `json:"granularity"`
}
