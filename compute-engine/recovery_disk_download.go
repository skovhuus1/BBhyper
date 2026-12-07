package compute

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const RecoveryDownloadCacheDirectory = "bbhyper/recovery-downloads"

var ErrRecoveryNotRegularFile = errors.New("the selected guest path does not identify a regular file")

type RecoveredFile struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type RecoveryDownloadRequest struct {
	ID    string                `json:"id"`
	Query RecoveryDiskFileQuery `json:"query"`
}

func (r RecoveryDownloadRequest) Valid() bool {
	return ValidID(r.ID) && r.Query.Action == "entry" && r.Query.Valid() && r.Query.guestPath() != "/"
}

type RecoveryDownload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	RecoveredFile
}

func (r RecoveryDownload) Valid() bool {
	return ValidID(r.ID) && r.Name != "" && len(r.Name) <= 1024 && recoveryDownloadName(r.Name) == r.Name &&
		r.Bytes >= 0 && ValidMediaDigest(r.SHA256)
}

func (r RecoveryDownload) ETag() string {
	return fmt.Sprintf(`"sha256-%s"`, r.SHA256)
}

type RecoveryDownloadWorkerResult struct {
	Download  *RecoveryDownload `json:"download,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

func recoveryDownloadName(guestPath string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, path.Base(strings.ToValidUTF8(guestPath, string(utf8.RuneError))))
	if name == "." || name == ".." || strings.TrimSpace(name) == "" {
		return "recovered-file"
	}
	return name
}
