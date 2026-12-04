package compute

const (
	BackupTrackingUnsupported  = "unsupported"
	BackupTrackingUnconfigured = "unconfigured"
	BackupTrackingActive       = "tracking"
	BackupTrackingNeedsFull    = "needs_full"
	BackupTrackingPartial      = "partial"
)

type BackupTrackingReport struct {
	VMID  string `json:"vmId"`
	State string `json:"state"`
}

func (r BackupTrackingReport) Valid(vm string) bool {
	if !ValidID(vm) || r.VMID != vm {
		return false
	}
	switch r.State {
	case BackupTrackingUnsupported, BackupTrackingUnconfigured, BackupTrackingActive,
		BackupTrackingNeedsFull, BackupTrackingPartial:
		return true
	}
	return false
}

type runtimeDiskBitmap struct {
	Name         string `json:"name"`
	Recording    bool   `json:"recording"`
	Persistent   bool   `json:"persistent"`
	Inconsistent bool   `json:"inconsistent"`
	Granularity  uint64 `json:"granularity"`
}
