package backup

import (
	"errors"
	"regexp"
)

const (
	NativeBackupStateDir = "/var/lib/bbhyper/backup-node"
	NativeBackupUnit     = "bbh-backup-node.service"
	NativeBackupPort     = "9452"
	nativeBackupPath     = "/v1/repositories/"
	nativeBackupHeader   = "X-BBHyper-Backup-Role"
	nativeBackupVersion  = "native-v1"
	nativeBackupExports  = 128
)

var (
	ErrNativeBackupNode = errors.New("invalid or unavailable BBHyper backup node")
	nativeBackupToken   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	nativeBackupStage   = regexp.MustCompile(`^\.bbhyper-webdav-[a-f0-9]{32}$`)
)

type NativeBackupNodeCommand struct {
	Action     string `json:"action"`
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	LimitBytes uint64 `json:"limitBytes,omitempty"`
}

func (request NativeBackupNodeCommand) Valid() bool {
	switch request.Action {
	case "status", "enable", "disable":
		return request.ID == "" && request.Name == "" && request.LimitBytes == 0
	case "create-export":
		return ValidID(request.ID) && validRepositoryName(request.Name) &&
			(request.LimitBytes == 0 || request.LimitBytes >= 1<<30 && request.LimitBytes <= 1<<60)
	case "enable-export", "disable-export", "rotate-token":
		return ValidID(request.ID) && request.Name == "" && request.LimitBytes == 0
	default:
		return false
	}
}

type NativeBackupExport struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	LimitBytes uint64 `json:"limitBytes,omitempty"`
}

type NativeBackupNodeState struct {
	Enabled              bool                 `json:"enabled"`
	Serving              bool                 `json:"serving"`
	Origin               string               `json:"origin,omitempty"`
	CertificateAuthority string               `json:"certificateAuthority,omitempty"`
	Exports              []NativeBackupExport `json:"exports"`
	Token                string               `json:"token,omitempty"`
	TokenExportID        string               `json:"tokenExportId,omitempty"`
}
