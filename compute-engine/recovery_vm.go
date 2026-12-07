package compute

import (
	"errors"

	"virtualization-platform/storage-engine"
)

var (
	ErrRecoverySourceMissing = errors.New("no matching unregistered system disk on this host")
	ErrRecoverySourceReview  = errors.New("the recovery source needs further inspection")
)

// RecoverySystemDisk selects a local system disk by its former VM identity,
// or an exact OpenZFS volume by both GUIDs.
type RecoverySystemDisk struct {
	VMID                   string              `json:"vmId"`
	ZFSVolume              storage.VMVolumeRef `json:"zfsVolume,omitzero"`
	ConfirmMigrationRecord bool                `json:"confirmMigrationRecord,omitempty"`
	ExpectedRevision       string              `json:"expectedRevision,omitempty"`
	ExpectedBytes          uint64              `json:"expectedBytes,omitempty"`
}

func (source RecoverySystemDisk) Valid() bool {
	if !ValidID(source.VMID) || (source.ExpectedRevision != "" || source.ExpectedBytes != 0) &&
		(!ValidMediaDigest(source.ExpectedRevision) || source.ExpectedBytes == 0) {
		return false
	}
	if source.ZFSVolume == (storage.VMVolumeRef{}) {
		return !source.ConfirmMigrationRecord
	}
	return source.ZFSVolume.Valid()
}
