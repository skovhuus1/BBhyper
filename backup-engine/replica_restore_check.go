package backup

import "time"

type ReplicaRestoreCheckRequest struct {
	VMID           string `json:"vmId"`
	ReplicaID      string `json:"replicaId"`
	StoreID        string `json:"storeId"`
	PointID        string `json:"pointId"`
	ManifestSHA256 string `json:"manifestSha256"`
	RestoreCheckSettings
}

func (input ReplicaRestoreCheckRequest) Valid() bool {
	return ValidID(input.VMID) && ValidID(input.ReplicaID) && ValidID(input.StoreID) && ValidID(input.PointID) &&
		digestPattern.MatchString(input.ManifestSHA256) && input.RestoreCheckSettings.Valid()
}

type ReplicaRestoreCheckStatus struct {
	RestoreCheckStatus
	CapturedAt       time.Time `json:"capturedAt,omitzero"`
	ActualRPOSeconds *int64    `json:"actualRpoSeconds,omitempty"`
	ActualRTOSeconds *int64    `json:"actualRtoSeconds,omitempty"`
}

func (status ReplicaRestoreCheckStatus) Valid(id string, input ReplicaRestoreCheckRequest) bool {
	if !input.Valid() || !status.validForPoint(id, input.PointID, input.ManifestSHA256, input.Application) {
		return false
	}
	report := status.Report
	if report == nil {
		return status.CapturedAt.IsZero() && status.ActualRPOSeconds == nil && status.ActualRTOSeconds == nil
	}
	if status.CapturedAt.IsZero() || !sameRecoverySeconds(status.ActualRPOSeconds, RecoverySeconds(status.CapturedAt, report.StartedAt)) {
		return false
	}
	if status.State == "completed" && report.ReadyAt.IsZero() {
		return false
	}
	return sameRecoverySeconds(status.ActualRTOSeconds, RecoverySeconds(report.StartedAt, report.ReadyAt))
}

func RecoverySeconds(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	value := int64(end.Sub(start) / time.Second)
	return &value
}

func sameRecoverySeconds(reported, expected *int64) bool {
	if reported == nil || expected == nil {
		return reported == nil && expected == nil
	}
	return *reported == *expected
}
