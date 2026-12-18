package backup

import (
	"time"

	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

const RestoreDataStorageUnavailable = "backup_restore_data_storage_unavailable"

type RestoreRequest struct {
	VerificationRequest
	Name               string                    `json:"name,omitempty"`
	NetworkVLAN        uint16                    `json:"networkVlan,omitempty"`
	NetworkGeneration  string                    `json:"networkGeneration,omitempty"`
	AdditionalNetworks network.VMNetworkMappings `json:"additionalNetworks,omitempty"`
	ZFSPoolGUID        string                    `json:"zfsPoolGuid,omitempty"`
	DataStorageID      string                    `json:"dataStorageId,omitempty"`
	VMID               string                    `json:"replaceVmId,omitempty"`
	ReplaceRevision    string                    `json:"replaceRevision,omitempty"`
	ConfirmName        string                    `json:"confirmName,omitempty"`
}

func (input RestoreRequest) Destination(jobID string) string {
	if input.VMID != "" {
		return input.VMID
	}
	return jobID
}

func (input RestoreRequest) Valid() bool {
	replacementValid := input.VMID == "" && input.ReplaceRevision == "" && input.ConfirmName == "" ||
		ValidID(input.VMID) && network.ValidRevision(input.ReplaceRevision) && validRepositoryName(input.ConfirmName) &&
			input.Name == "" && input.ZFSPoolGUID == "" && input.DataStorageID == ""
	return replacementValid && input.VerificationRequest.Valid() && (input.Name == "" || validRepositoryName(input.Name)) &&
		(input.ZFSPoolGUID == "" || storage.ValidZFSGUID(input.ZFSPoolGUID)) &&
		(input.DataStorageID == "" || ValidID(input.DataStorageID)) &&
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
			status.Receipt.RestoreRequest == input && status.Receipt.VMID == input.Destination(id) && (input.VMID == "" || status.Receipt.VMName == input.ConfirmName) &&
			validRepositoryName(status.Receipt.VMName) && !status.Receipt.RestoredAt.IsZero() && status.Receipt.VirtualBytes > 0
	}
	return false
}

func RestoreFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_restore_failed",
		"backup_restore_zfs_size", "vm_zfs_pool_unavailable", "vm_zfs_volume_changed",
		RestoreDataStorageUnavailable, "backup_restore_no_data_disks",
		"backup_restore_conflict", "vm_modern_cpu_unavailable", "vm_disk_capacity", "vm_firmware_unavailable", "port_group_plan_changed", "vm_network_missing",
		"backup_restore_network_mapping", "backup_restore_offsite_cleanup_failed",
		"backup_restore_target_changed", "backup_restore_target_running", "backup_restore_target_protected",
		"backup_restore_target_unsupported", "backup_restore_replacement_in_progress", "backup_sftp_host_key", "backup_s3_object_lock", "backup_rsync_host_key":
		return true
	}
	return false
}
