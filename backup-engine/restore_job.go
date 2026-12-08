package backup

import (
	"time"

	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type RestoreRequest struct {
	VerificationRequest
	Name               string                    `json:"name,omitempty"`
	NetworkVLAN        uint16                    `json:"networkVlan,omitempty"`
	NetworkGeneration  string                    `json:"networkGeneration,omitempty"`
	AdditionalNetworks network.VMNetworkMappings `json:"additionalNetworks,omitempty"`
	ZFSPoolGUID        string                    `json:"zfsPoolGuid,omitempty"`
}

func (input RestoreRequest) Valid() bool {
	return input.VerificationRequest.Valid() && (input.Name == "" || validRepositoryName(input.Name)) &&
		(input.ZFSPoolGUID == "" || storage.ValidZFSGUID(input.ZFSPoolGUID)) &&
		input.AdditionalNetworks.Valid() &&
		((input.NetworkVLAN == 0 && input.NetworkGeneration == "") ||
			(input.NetworkVLAN > 0 && input.NetworkVLAN <= network.MaxVLAN && network.ValidRevision(input.NetworkGeneration)))
}

type RestoreReceipt struct {
	RestoreRequest
	VMID         string    `json:"vmId"`
	VMName       string    `json:"vmName"`
	RestoredAt   time.Time `json:"restoredAt"`
	VirtualBytes uint64    `json:"virtualBytes"`
}

type RestoreStatus struct {
	State     string          `json:"state"`
	Receipt   *RestoreReceipt `json:"receipt,omitempty"`
	ErrorCode string          `json:"errorCode,omitempty"`
}

func (status RestoreStatus) Valid(id string, input RestoreRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && RestoreFailure(status.ErrorCode)
	case "completed":
		return status.Receipt != nil && status.ErrorCode == "" && input.Valid() && ValidID(id) &&
			status.Receipt.RestoreRequest == input && status.Receipt.VMID == id &&
			validRepositoryName(status.Receipt.VMName) && !status.Receipt.RestoredAt.IsZero() && status.Receipt.VirtualBytes > 0
	}
	return false
}

func RestoreFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_restore_failed",
		"backup_restore_zfs_size", "vm_zfs_pool_unavailable", "vm_zfs_volume_changed",
		"backup_restore_conflict", "vm_disk_capacity", "vm_firmware_unavailable", "port_group_plan_changed", "vm_network_missing",
		"backup_restore_network_mapping", "backup_restore_offsite_cleanup_failed", "backup_sftp_host_key", "backup_s3_object_lock", "backup_rsync_host_key":
		return true
	}
	return false
}
