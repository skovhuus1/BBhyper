package compute

import (
	"time"

	"virtualization-platform/storage-engine"
)

const (
	LocalReplicationBaseMissing = "vm_replication_base"
	LocalReplicationConflict    = "vm_replication_conflict"
	LocalReplicationUnavailable = "vm_replication_unavailable"
	LocalReplicationRevision    = "vm_revision_changed"
	LocalReplicationUnknown     = "vm_replication_unknown"
	LocalReplicationNeedsStop   = "vm_replication_requires_stopped"
	LocalReplicationNeedsStart  = "vm_replication_requires_running"
	LocalReplicationLiveLayout  = "vm_replication_live_layout"
	LocalReplicationStore       = "vm_replication_datastore_unavailable"
	LocalReplicationSpace       = "vm_replication_datastore_full"
)

type LocalReplicationSpec struct {
	OperationID         string                     `json:"operationId"`
	VMID                string                     `json:"vmId"`
	Revision            string                     `json:"revision"`
	ReplicaID           string                     `json:"replicaId"`
	DestinationPoolGUID string                     `json:"destinationPoolGuid,omitempty"`
	DestinationStoreID  string                     `json:"destinationStoreId,omitempty"`
	Live                bool                       `json:"live,omitempty"`
	Base                *storage.VMReplicationBase `json:"base,omitempty"`
}

func (s LocalReplicationSpec) Valid() bool {
	if !ValidID(s.OperationID) || !ValidID(s.VMID) || !ValidID(s.ReplicaID) ||
		!ValidMediaDigest(s.Revision) {
		return false
	}
	if s.DestinationStoreID != "" {
		return ValidID(s.DestinationStoreID) && s.DestinationPoolGUID == "" && s.Base == nil
	}
	if s.Live || !storage.ValidZFSGUID(s.DestinationPoolGUID) {
		return false
	}
	return s.Base == nil && s.ReplicaID == s.OperationID ||
		s.Base != nil && ValidID(s.Base.OperationID) && s.Base.OperationID != s.OperationID &&
			storage.ValidZFSGUID(s.Base.VolumeGUID) && storage.ValidZFSGUID(s.Base.SnapshotGUID)
}

type LocalReplicationStatus struct {
	State     string                       `json:"state"`
	Point     *storage.LocalVMReplicaPoint `json:"point,omitempty"`
	FilePoint *LocalQCOW2ReplicaPoint      `json:"filePoint,omitempty"`
	ErrorCode string                       `json:"errorCode,omitempty"`
}

type LocalQCOW2ReplicaPoint struct {
	OperationID        string    `json:"operationId"`
	ReplicaID          string    `json:"replicaId"`
	DestinationStoreID string    `json:"destinationStoreId"`
	ManifestSHA256     string    `json:"manifestSha256"`
	CapturedAt         time.Time `json:"capturedAt"`
	FullDisks          int       `json:"fullDisks"`
	IncrementalDisks   int       `json:"incrementalDisks"`
	ChunkSourceBytes   uint64    `json:"chunkSourceBytes"`
	ChunkWrittenBytes  uint64    `json:"chunkWrittenBytes"`
	Live               bool      `json:"live,omitempty"`
	Reused             bool      `json:"reused,omitempty"`
}

func (p LocalQCOW2ReplicaPoint) Valid(spec LocalReplicationSpec) bool {
	return p.OperationID == spec.OperationID && p.ReplicaID == spec.ReplicaID &&
		p.DestinationStoreID == spec.DestinationStoreID && p.Live == spec.Live &&
		ValidMediaDigest(p.ManifestSHA256) && !p.CapturedAt.IsZero() &&
		p.FullDisks >= 0 && p.IncrementalDisks >= 0 && p.FullDisks+p.IncrementalDisks > 0 &&
		p.FullDisks <= 1+len(VMDataDisks{}) && p.IncrementalDisks <= 1+len(VMDataDisks{}) &&
		p.FullDisks+p.IncrementalDisks <= 1+len(VMDataDisks{}) &&
		(!p.Reused || p.ChunkSourceBytes == 0 && p.ChunkWrittenBytes == 0)
}

func (s LocalReplicationStatus) Valid(spec LocalReplicationSpec) bool {
	switch s.State {
	case "pending":
		return s.Point == nil && s.FilePoint == nil && s.ErrorCode == ""
	case "failed":
		return s.Point == nil && s.FilePoint == nil && LocalReplicationFailure(s.ErrorCode)
	case "completed":
		if spec.DestinationStoreID != "" {
			return s.ErrorCode == "" && s.Point == nil && s.FilePoint != nil && s.FilePoint.Valid(spec)
		}
		point := s.Point
		return s.ErrorCode == "" && s.FilePoint == nil && point != nil && point.ReplicaID == spec.ReplicaID &&
			point.OperationID == spec.OperationID && point.DestinationPoolGUID == spec.DestinationPoolGUID &&
			storage.ValidZFSGUID(point.SnapshotGUID) && storage.ValidZFSGUID(point.VolumeGUID) && !point.CapturedAt.IsZero() &&
			point.Incremental == (spec.Base != nil) && (spec.Base == nil || spec.Base.VolumeGUID == point.VolumeGUID) &&
			(point.StreamBytes == 0) == point.Reused
	}
	return false
}

func LocalReplicationFailure(code string) bool {
	switch code {
	case LocalReplicationBaseMissing, LocalReplicationConflict, LocalReplicationUnavailable, LocalReplicationRevision,
		LocalReplicationNeedsStop, LocalReplicationNeedsStart, LocalReplicationLiveLayout, LocalReplicationStore, LocalReplicationSpace:
		return true
	}
	return false
}

// LiveQCOW2ReplicaConfigured checks definition constraints. The running disk
// graph and its file identities must still be verified through QEMU.
func (vm Definition) LiveQCOW2ReplicaConfigured() bool {
	if vm.ZFSVolume.Valid() || vm.UbuntuAutoinstall || vm.GuestFirmware.Mode == FirmwareUEFI || vm.GuestFirmware.TPM2 {
		return false
	}
	for _, disk := range vm.DataDisks {
		if disk.Disconnected {
			return false
		}
	}
	return true
}
