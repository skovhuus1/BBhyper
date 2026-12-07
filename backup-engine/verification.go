package backup

import (
	"encoding/json"
	"math"
	"time"
)

type VerificationRequest struct {
	RepositoryID   string `json:"repositoryId"`
	PointID        string `json:"pointId"`
	ManifestSHA256 string `json:"manifestSha256"`
	Offsite        bool   `json:"offsite,omitempty"`
}

func (input VerificationRequest) Valid() bool {
	return ValidID(input.RepositoryID) && ValidID(input.PointID) && digestPattern.MatchString(input.ManifestSHA256)
}

type VerificationReceipt struct {
	VerificationRequest
	VerifiedAt     time.Time            `json:"verifiedAt"`
	Files          int                  `json:"files"`
	ProtectedUntil time.Time            `json:"protectedUntil,omitzero"`
	Disks          *VerifiedBackupDisks `json:"disks,omitempty"`
	VM             *VerifiedBackupVM    `json:"vm,omitempty"`
}

type VerifiedBackupVM struct {
	Name                      string                `json:"name"`
	AdditionalNetworkAdapters []PointNetworkAdapter `json:"additionalNetworkAdapters,omitempty"`
}

func verifiedRestoreVM(manifest Manifest) *VerifiedBackupVM {
	var vm VerifiedBackupVM
	if json.Unmarshal(manifest.Definition, &vm) != nil || !vm.valid() {
		return nil
	}
	return &vm
}

func (vm *VerifiedBackupVM) valid() bool {
	return vm == nil || (validRepositoryName(vm.Name) && validPointNetworkAdapters(vm.AdditionalNetworkAdapters))
}

type VerifiedBackupDisks struct {
	SystemBytes             uint64          `json:"systemBytes"`
	DataDisks               []PointDataDisk `json:"dataDisks,omitempty"`
	DataDiskMetadataInvalid bool            `json:"dataDiskMetadataInvalid,omitempty"`
}

func (disks *VerifiedBackupDisks) valid() bool {
	return disks == nil || (disks.SystemBytes > 0 && disks.SystemBytes <= math.MaxInt64 &&
		(!disks.DataDiskMetadataInvalid || len(disks.DataDisks) == 0) && validPointDataDisks("", disks.DataDisks))
}

type VerificationStatus struct {
	State     string               `json:"state"`
	Receipt   *VerificationReceipt `json:"receipt,omitempty"`
	ErrorCode string               `json:"errorCode,omitempty"`
}

func (status VerificationStatus) Valid(input VerificationRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		return status.Receipt == nil && VerificationFailure(status.ErrorCode)
	case "completed":
		return status.Receipt != nil && status.ErrorCode == "" && input.Valid() &&
			status.Receipt.VerificationRequest == input && !status.Receipt.VerifiedAt.IsZero() &&
			status.Receipt.Files >= 1 && status.Receipt.Files <= 34 && status.Receipt.Disks.valid() && status.Receipt.VM.valid()
	}
	return false
}

func VerificationFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_verify_failed", "backup_sftp_host_key", "backup_s3_object_lock", "backup_rsync_host_key":
		return true
	}
	return false
}
