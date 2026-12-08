package compute

import (
	"crypto/sha256"
	"fmt"
	"path"
	"strings"

	"virtualization-platform/backup-engine"
)

type BackupMountSelection struct {
	Source         backup.VerificationRequest `json:"source"`
	DiskID         string                     `json:"diskId,omitempty"`
	Device         string                     `json:"device"`
	OffsiteStageID string                     `json:"offsiteStageId,omitempty"`
}

func (s BackupMountSelection) Valid() bool {
	return s.Source.Valid() && (s.DiskID == "" || backup.ValidID(s.DiskID)) && validBackupMountDevice(s.Device) &&
		((s.Source.Offsite && backup.ValidID(s.OffsiteStageID)) || (!s.Source.Offsite && s.OffsiteStageID == ""))
}

func validBackupMountDevice(device string) bool {
	return len(device) <= 512 && validGuestDevice(device) && !strings.ContainsRune(device, ':')
}

type BackupMountOperation struct {
	ID        string                `json:"id"`
	Action    string                `json:"action"`
	Selection *BackupMountSelection `json:"selection,omitempty"`
}

func (o BackupMountOperation) Valid() bool {
	if !ValidID(o.ID) {
		return false
	}
	switch o.Action {
	case "start":
		return o.Selection != nil && o.Selection.Valid()
	case "status", "stop":
		return o.Selection == nil
	default:
		return false
	}
}

// BackupMountSessionID binds a mount to one user's recovery point on one host.
// The management server derives it from its authenticated request context.
func BackupMountSessionID(organization, user, host, repository, point string) string {
	sum := sha256.Sum256([]byte("bbhyper-backup-mount-v1:" + strings.Join([]string{organization, user, host, repository, point}, ":")))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

const backupMountUnitPrefix = "bbhyper-backup-mount-"

func backupMountWork(id string) string {
	return path.Join("/run", backupMountUnitPrefix+id)
}

type BackupMountStatus struct {
	State      string `json:"state"`
	Mountpoint string `json:"mountpoint,omitempty"`
	DiskID     string `json:"diskId,omitempty"`
	Device     string `json:"device,omitempty"`
	ErrorCode  string `json:"errorCode,omitempty"`
}

func (s BackupMountStatus) Valid(id string) bool {
	if s.State == "mounted" {
		return s.Mountpoint == path.Join(backupMountWork(id), "disk") && validBackupMountDevice(s.Device) &&
			(s.DiskID == "" || backup.ValidID(s.DiskID)) && s.ErrorCode == ""
	}
	if s.Mountpoint != "" || s.DiskID != "" || s.Device != "" {
		return false
	}
	switch s.State {
	case "idle", "preparing", "stopping", "expired":
		return s.ErrorCode == ""
	case "failed":
		switch s.ErrorCode {
		case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_data_disk_missing",
			"backup_file_preparation_expired", "backup_mount_failed":
			return true
		}
	}
	return false
}
