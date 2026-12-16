package backup

import "time"

type CreationRequest struct {
	Live         bool   `json:"live,omitempty"`
	RepositoryID string `json:"repositoryId"`
	VMID         string `json:"vmId"`
	Revision     string `json:"revision"`
}

func (input CreationRequest) Valid() bool {
	return ValidID(input.RepositoryID) && ValidID(input.VMID) && digestPattern.MatchString(input.Revision)
}

type CreationReceipt struct {
	CreationRequest
	PointID        string    `json:"pointId"`
	ManifestSHA256 string    `json:"manifestSha256"`
	CreatedAt      time.Time `json:"createdAt"`
	VirtualBytes   uint64    `json:"virtualBytes"`
	StoredBytes    uint64    `json:"storedBytes"`
	Mode           string    `json:"mode,omitempty"`
	BasePointID    string    `json:"basePointId,omitempty"`
}

type CreationStatus struct {
	State     string           `json:"state"`
	Receipt   *CreationReceipt `json:"receipt,omitempty"`
	ErrorCode string           `json:"errorCode,omitempty"`
}

func (status CreationStatus) Valid(id string, input CreationRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && CreationFailure(status.ErrorCode)
	case "completed":
		return status.Receipt != nil && status.ErrorCode == "" && input.Valid() && ValidID(id) &&
			status.Receipt.CreationRequest == input && status.Receipt.PointID == id &&
			digestPattern.MatchString(status.Receipt.ManifestSHA256) && !status.Receipt.CreatedAt.IsZero() &&
			status.Receipt.VirtualBytes > 0 && status.Receipt.StoredBytes > 0 && status.Receipt.validMode()
	}
	return false
}

func (receipt CreationReceipt) validMode() bool {
	switch receipt.Mode {
	case "", FullDiskBackup:
		return receipt.BasePointID == ""
	case IncrementalDiskBackup:
		return ValidID(receipt.BasePointID) && receipt.BasePointID != receipt.PointID
	}
	return false
}

func CreationFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_create_failed",
		"backup_vm_active", "vm_revision_changed", "backup_create_conflict", "vm_disk_capacity", "backup_repository_capacity", "backup_vm_no_disk":
		return true
	}
	return false
}
