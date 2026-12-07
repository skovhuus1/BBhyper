package compute

import (
	"encoding/base64"
	"errors"
	"path"
	"strings"
	"unicode/utf8"

	"virtualization-platform/backup-engine"
)

const (
	GuestRecoveryCacheDirectory = "bbhyper/guestfs"
	RecoveryFilePageSize        = 200
)

var ErrRecoveryDiskFileFormat = errors.New("file recovery requires a standalone QCOW2 disk")
var ErrRecoveryBackupPointMissing = errors.New("the selected backup point could not be found")
var ErrRecoveryBackupStageExpired = errors.New("the prepared offsite backup is unavailable or expired")

type BackupFilesystem struct {
	Device string `json:"device"`
	Type   string `json:"type"`
}

type BackupDirectoryEntry struct {
	Name       string `json:"name"`
	NameBase64 string `json:"nameBase64,omitempty"`
}

type RecoveryDiskFileQuery struct {
	Source         RecoveryDiskAnalysisRequest `json:"source,omitzero"`
	Backup         *backup.VerificationRequest `json:"backup,omitempty"`
	BackupDiskID   string                      `json:"backupDiskId,omitempty"`
	OffsiteStageID string                      `json:"offsiteStageId,omitempty"`
	Action         string                      `json:"action"`
	Device         string                      `json:"device,omitempty"`
	PathBase64     string                      `json:"pathBase64,omitempty"`
	Offset         int                         `json:"offset,omitempty"`
}

func (q RecoveryDiskFileQuery) guestPath() string {
	if len(q.PathBase64) > base64.StdEncoding.EncodedLen(4095) {
		return ""
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(q.PathBase64)
	if err != nil || base64.StdEncoding.EncodeToString(raw) != q.PathBase64 || !validGuestPath(string(raw)) {
		return ""
	}
	return string(raw)
}

func (q RecoveryDiskFileQuery) Valid() bool {
	if q.Backup == nil {
		if !q.Source.Valid() || q.BackupDiskID != "" || q.OffsiteStageID != "" {
			return false
		}
	} else if q.Source != (RecoveryDiskAnalysisRequest{}) || !q.Backup.Valid() ||
		q.Backup.Offsite != (q.OffsiteStageID != "") || (q.OffsiteStageID != "" && !backup.ValidID(q.OffsiteStageID)) ||
		(q.BackupDiskID != "" && !backup.ValidID(q.BackupDiskID)) {
		return false
	}
	if q.Offset < 0 || q.Offset > 16<<20 {
		return false
	}
	switch q.Action {
	case "filesystems":
		return q.Device == "" && q.PathBase64 == "" && q.Offset == 0
	case "directory":
		return validGuestDevice(q.Device) && q.guestPath() != ""
	case "entry":
		return validGuestDevice(q.Device) && q.guestPath() != "" && q.Offset == 0
	default:
		return false
	}
}

type RecoveryDiskFilePage struct {
	Action      string                 `json:"action"`
	Filesystems []BackupFilesystem     `json:"filesystems,omitempty"`
	Entries     []BackupDirectoryEntry `json:"entries,omitempty"`
	NextOffset  int                    `json:"nextOffset,omitempty"`
	Kind        string                 `json:"kind,omitempty"`
}

type RecoveryDiskFileWorkerResult struct {
	Page      *RecoveryDiskFilePage `json:"page,omitempty"`
	ErrorCode string                `json:"errorCode,omitempty"`
}

func (p RecoveryDiskFilePage) ValidFor(query RecoveryDiskFileQuery) bool {
	if p.Action != query.Action || !query.Valid() {
		return false
	}
	switch p.Action {
	case "filesystems":
		if len(p.Filesystems) > 1024 || len(p.Entries) != 0 || p.NextOffset != 0 || p.Kind != "" {
			return false
		}
		for _, fs := range p.Filesystems {
			if !validGuestDevice(fs.Device) || fs.Type == "" || len(fs.Type) > 64 || strings.ContainsAny(fs.Type, "\x00\r\n") {
				return false
			}
		}
	case "directory":
		if len(p.Filesystems) != 0 || len(p.Entries) > RecoveryFilePageSize || p.Kind != "" ||
			p.NextOffset != 0 && (len(p.Entries) != RecoveryFilePageSize || p.NextOffset != query.Offset+len(p.Entries)) {
			return false
		}
		for _, entry := range p.Entries {
			if !entry.valid() {
				return false
			}
		}
	case "entry":
		if len(p.Filesystems) != 0 || len(p.Entries) != 0 || p.NextOffset != 0 {
			return false
		}
		return p.Kind == "directory" || p.Kind == "file" || p.Kind == "other"
	}
	return true
}

func (e BackupDirectoryEntry) valid() bool {
	raw := e.Name
	if e.NameBase64 != "" {
		decoded, err := base64.StdEncoding.Strict().DecodeString(e.NameBase64)
		if err != nil || utf8.Valid(decoded) || base64.StdEncoding.EncodeToString(decoded) != e.NameBase64 ||
			strings.ToValidUTF8(string(decoded), "\uFFFD") != e.Name {
			return false
		}
		raw = string(decoded)
	}
	return len(raw) > 0 && len(raw) <= 255 && raw != "." && raw != ".." && !strings.ContainsAny(raw, "/\x00")
}

func validGuestPath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && len(p) < 4096 && !strings.ContainsRune(p, 0)
}

func validGuestDevice(device string) bool {
	device = strings.TrimPrefix(device, "btrfsvol:")
	return strings.HasPrefix(device, "/dev/") && validGuestPath(device) && !strings.ContainsAny(device, "\r\n")
}
