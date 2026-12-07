package backup

import (
	"math"
	"path"
	"time"
)

const DiskRestoreDirectory = ".bbhyper-restored-disks"

type DiskRestoreRequest struct {
	VerificationRequest
	DiskID    string `json:"diskId,omitempty"`
	StorageID string `json:"storageId,omitempty"`
}

func (input DiskRestoreRequest) Valid() bool {
	return input.VerificationRequest.Valid() && (input.DiskID == "" || ValidID(input.DiskID)) &&
		(input.StorageID == "" || ValidID(input.StorageID))
}

func RestoredDiskName(id string) string { return "restore-" + id + ".qcow2" }

type DiskRestoreReceipt struct {
	DiskRestoreRequest
	DiskName     string    `json:"diskName"`
	StorageName  string    `json:"storageName,omitempty"`
	Directory    string    `json:"directory,omitempty"`
	RestoredAt   time.Time `json:"restoredAt"`
	VirtualBytes uint64    `json:"virtualBytes"`
}

type DiskRestoreStatus struct {
	State     string              `json:"state"`
	Receipt   *DiskRestoreReceipt `json:"receipt,omitempty"`
	ErrorCode string              `json:"errorCode,omitempty"`
}

func (status DiskRestoreStatus) Valid(id string, input DiskRestoreRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && DiskRestoreFailure(status.ErrorCode)
	case "completed":
		receipt := status.Receipt
		return receipt != nil && status.ErrorCode == "" && input.Valid() && ValidID(id) &&
			receipt.DiskRestoreRequest == input && receipt.DiskName == RestoredDiskName(id) && receipt.validDestination() &&
			!receipt.RestoredAt.IsZero() && receipt.VirtualBytes > 0 && receipt.VirtualBytes <= math.MaxInt64
	}
	return false
}

func (receipt DiskRestoreReceipt) validDestination() bool {
	if receipt.StorageID == "" {
		return receipt.StorageName == "" && receipt.Directory == ""
	}
	dir := receipt.Directory
	mount := path.Dir(dir)
	return validRepositoryName(receipt.StorageName) && path.Clean(dir) == dir && path.Base(dir) == DiskRestoreDirectory &&
		(mount == localBackupRoot || path.Dir(mount) == localBackupVolumes && path.Base(mount) == receipt.StorageName)
}

func DiskRestoreFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_data_disk_missing",
		"backup_disk_restore_conflict", "backup_disk_restore_failed", "backup_disk_restore_storage_unavailable",
		"backup_disk_restore_offsite_cleanup_failed", "backup_sftp_host_key", "backup_rsync_host_key", "vm_disk_capacity":
		return true
	}
	return false
}
