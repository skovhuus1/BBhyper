package backup

import "time"

const FilePreparationLifetime = 45 * time.Minute

type FilePreparationReceipt struct {
	VerificationRequest
	ID         string              `json:"id"`
	PreparedAt time.Time           `json:"preparedAt"`
	ExpiresAt  time.Time           `json:"expiresAt"`
	Disks      VerifiedBackupDisks `json:"disks"`
}

func (receipt FilePreparationReceipt) Valid(id string, input VerificationRequest) bool {
	return ValidID(id) && input.Valid() && input.Offsite && receipt.ID == id &&
		receipt.VerificationRequest == input && !receipt.PreparedAt.IsZero() &&
		receipt.ExpiresAt.Equal(receipt.PreparedAt.Add(FilePreparationLifetime)) && receipt.Disks.valid()
}

type FilePreparationStatus struct {
	State     string                  `json:"state"`
	Receipt   *FilePreparationReceipt `json:"receipt,omitempty"`
	ErrorCode string                  `json:"errorCode,omitempty"`
}

func (status FilePreparationStatus) Valid(id string, input VerificationRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && FilePreparationFailure(status.ErrorCode)
	case "completed":
		return status.Receipt != nil && status.ErrorCode == "" && status.Receipt.Valid(id, input)
	default:
		return false
	}
}

func FilePreparationFailure(code string) bool {
	return VerificationFailure(code) || code == "vm_disk_capacity" || code == "backup_file_preparation_cleanup_failed"
}
