package backup

import "time"

type CopyRequest struct {
	VerificationRequest
	DestinationRepositoryID string `json:"destinationRepositoryId"`
}

func (input CopyRequest) Valid() bool {
	return !input.Offsite && input.VerificationRequest.Valid() && ValidID(input.DestinationRepositoryID) &&
		input.DestinationRepositoryID != input.RepositoryID
}

type CopyReceipt struct {
	CopyRequest
	CopiedAt       time.Time `json:"copiedAt"`
	Files          int       `json:"files"`
	StoredBytes    uint64    `json:"storedBytes"`
	Reused         bool      `json:"reused,omitempty"`
	ProtectedUntil time.Time `json:"protectedUntil,omitzero"`
}

type CopyStatus struct {
	State     string       `json:"state"`
	Receipt   *CopyReceipt `json:"receipt,omitempty"`
	ErrorCode string       `json:"errorCode,omitempty"`
}

func (status CopyStatus) Valid(input CopyRequest) bool {
	if !input.Valid() {
		return false
	}
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && CopyFailure(status.ErrorCode)
	case "completed":
		return status.Receipt != nil && status.ErrorCode == "" && status.Receipt.CopyRequest == input &&
			!status.Receipt.CopiedAt.IsZero() && status.Receipt.Files >= 1 && status.Receipt.Files <= 34 && status.Receipt.StoredBytes > 0
	default:
		return false
	}
}

func CopyFailure(code string) bool {
	if TapeVolumeFailure(code) {
		return true
	}
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_copy_failed",
		"backup_copy_conflict", "vm_disk_capacity", "backup_repository_capacity", "backup_sftp_host_key", "backup_sftp_capabilities", "backup_s3_object_lock", "backup_webdav_capabilities", "backup_ftps_capabilities",
		"backup_rsync_host_key", "backup_rsync_capabilities":
		return true
	default:
		return false
	}
}
