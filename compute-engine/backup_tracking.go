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
