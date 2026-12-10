package backup

import (
	"errors"
	"time"
)

var ErrReplicaTransferBase = errors.New("shared replica base is unavailable or invalid")

type ReplicaTransferSpec struct {
	VMID               string `json:"vmId"`
	PointID            string `json:"pointId"`
	ManifestSHA256     string `json:"manifestSha256"`
	BasePointID        string `json:"basePointId,omitempty"`
	BaseManifestSHA256 string `json:"baseManifestSha256,omitempty"`
}

func (s ReplicaTransferSpec) Valid() bool {
	if !ValidID(s.VMID) || !ValidID(s.PointID) || !digestPattern.MatchString(s.ManifestSHA256) {
		return false
	}
	if s.BasePointID == "" {
		return s.BaseManifestSHA256 == ""
	}
	return ValidID(s.BasePointID) && s.BasePointID != s.PointID && digestPattern.MatchString(s.BaseManifestSHA256)
}

type ReplicaTransferReceipt struct {
	ReplicaTransferSpec
	CapturedAt    time.Time `json:"capturedAt"`
	ConfirmedAt   time.Time `json:"confirmedAt"`
	BytesReceived int64     `json:"bytesReceived"`
	Live          bool      `json:"live"`
	Reused        bool      `json:"reused"`
}

func (r ReplicaTransferReceipt) Valid(spec ReplicaTransferSpec) bool {
	return spec.Valid() && r.ReplicaTransferSpec == spec && !r.CapturedAt.IsZero() &&
		!r.ConfirmedAt.IsZero() && r.BytesReceived > 0
}
