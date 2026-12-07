package backup

import (
	"math"
	"time"
)

type DiskRestoreRequest struct {
	VerificationRequest
	DiskID string `json:"diskId,omitempty"`
}

func (input DiskRestoreRequest) Valid() bool {
	return !input.Offsite && input.VerificationRequest.Valid() && (input.DiskID == "" || ValidID(input.DiskID))
}

func RestoredDiskName(id string) string { return "restore-" + id + ".qcow2" }

type DiskRestoreReceipt struct {
	DiskRestoreRequest
	DiskName     string    `json:"diskName"`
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
			receipt.DiskRestoreRequest == input && receipt.DiskName == RestoredDiskName(id) &&
			!receipt.RestoredAt.IsZero() && receipt.VirtualBytes > 0 && receipt.VirtualBytes <= math.MaxInt64
	}
	return false
}

func DiskRestoreFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_data_disk_missing",
		"backup_disk_restore_conflict", "backup_disk_restore_failed", "vm_disk_capacity":
		return true
	}
	return false
}
