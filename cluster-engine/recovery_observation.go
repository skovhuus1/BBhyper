package cluster

import "time"

type RecoveryObservation struct {
	State     string               `json:"state"`
	ClusterID string               `json:"clusterId,omitempty"`
	Total     int                  `json:"total"`
	Verified  int                  `json:"verified"`
	Staged    int                  `json:"staged"`
	VMs       []RecoveryObservedVM `json:"vms,omitempty"`
}

type RecoveryObservedVM struct {
	ID         string    `json:"vmId"`
	Owner      string    `json:"ownerNodeId,omitempty"`
	State      string    `json:"state"`
	VerifiedAt time.Time `json:"verifiedAt,omitzero"`
}

func (report RecoveryObservation) Valid() bool {
	switch report.State {
	case "unconfigured":
		return report.ClusterID == "" && report.Total == 0 && report.Verified == 0 && report.Staged == 0 && len(report.VMs) == 0
	case "inactive", "importing", "administrator-required":
		return uuidPattern.MatchString(report.ClusterID) && report.Total == 0 && report.Verified == 0 && report.Staged == 0 && len(report.VMs) == 0
	case "recovering", "finalizing":
		if !uuidPattern.MatchString(report.ClusterID) || report.Total != len(report.VMs) ||
			report.Verified < 0 || report.Staged < 0 || report.Staged > report.Verified || report.State == "recovering" && report.Staged != 0 {
			return false
		}
	default:
		return false
	}
	verified := 0
	previous := ""
	for _, row := range report.VMs {
		if !uuidPattern.MatchString(row.ID) || row.ID <= previous {
			return false
		}
		previous = row.ID
		if row.State == "awaiting-recovery" {
			if row.Owner != "" || !row.VerifiedAt.IsZero() {
				return false
			}
			continue
		}
		if !uuidPattern.MatchString(row.Owner) {
			return false
		}
		switch row.State {
		case "verified":
			if row.VerifiedAt.IsZero() {
				return false
			}
			verified++
		case "awaiting-verification", "restart-held":
			if !row.VerifiedAt.IsZero() {
				return false
			}
		default:
			return false
		}
	}
	return verified == report.Verified
}

func observeRecoveryReport(report RecoveryReadiness) RecoveryObservation {
	view := RecoveryObservation{State: "recovering", ClusterID: report.ClusterID, Total: len(report.VMs),
		Verified: report.Verified, Staged: report.Staged, VMs: make([]RecoveryObservedVM, 0, len(report.VMs))}
	if report.Finalizing != "" {
		view.State = "finalizing"
	}
	for _, row := range report.VMs {
		item := RecoveryObservedVM{ID: row.VMID, Owner: row.Writer.Owner.NodeID, State: row.State}
		if row.Verification != nil {
			item.VerifiedAt = row.Verification.VerifiedAt
		}
		view.VMs = append(view.VMs, item)
	}
	return view
}
