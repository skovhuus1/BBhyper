package compute

import (
	"errors"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

var ErrRecoveryDiskInventoryUnavailable = errors.New("recovery disk inventory is unavailable")

// RecoveryDisk identifies a possible source for recovery. A recognized header
// or volume is discovery evidence. It does not attest to the guest's data.
type RecoveryDisk struct {
	VMID        string              `json:"vmId"`
	DiskID      string              `json:"diskId,omitempty"`
	Name        string              `json:"name"`
	Format      string              `json:"format"`
	SizeBytes   uint64              `json:"sizeBytes,omitempty"`
	Revision    string              `json:"revision,omitempty"`
	Review      bool                `json:"review,omitempty"`
	Retired     bool                `json:"retired,omitempty"`
	ZFSVolume   storage.VMVolumeRef `json:"zfsVolume,omitzero"`
	ZFSReadOnly bool                `json:"zfsReadOnly,omitempty"`
}

type RecoveryDiskInventory struct {
	Disks    []RecoveryDisk `json:"disks"`
	ZFSState string         `json:"zfsState"`
}

func (i RecoveryDiskInventory) Valid() bool {
	switch i.ZFSState {
	case "available", "unavailable", "unsupported":
	default:
		return false
	}
	if i.Disks == nil {
		return false
	}
	seen := make(map[[3]string]bool, len(i.Disks))
	for _, disk := range i.Disks {
		key := [3]string{disk.VMID, disk.Format, disk.Name}
		if !ValidID(disk.VMID) || disk.SizeBytes == 0 && !disk.Review ||
			(disk.Revision != "" && !ValidMediaDigest(disk.Revision)) || seen[key] {
			return false
		}
		seen[key] = true
		switch disk.Format {
		case "qcow2":
			if disk.ZFSVolume != (storage.VMVolumeRef{}) || disk.ZFSReadOnly {
				return false
			}
			if disk.DiskID == "" && disk.Name != "disk.qcow2" ||
				disk.DiskID != "" && (!ValidID(disk.DiskID) || disk.Name != backup.DataDiskName(disk.DiskID)) {
				return false
			}
		case "zvol":
			if i.ZFSState != "available" || disk.DiskID != "" || !disk.ZFSVolume.Valid() ||
				!storage.ValidVMVolumeDataset(disk.Name, disk.VMID) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
