package backup

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"unicode"
)

const SMBConnectionRequestLimit = 12 << 10

var ErrSMBConnection = errors.New("the configured SMB share could not be mounted")

type SMBConnectionRequest struct {
	RepositoryID              string `json:"repositoryId"`
	Host                      string `json:"host"`
	Share                     string `json:"share"`
	Domain                    string `json:"domain,omitempty"`
	User                      string `json:"user"`
	Password                  string `json:"password"`
	Subdirectory              string `json:"subdirectory,omitempty"`
	Version                   string `json:"version"`
	AllowUnencryptedTransport bool   `json:"allowUnencryptedTransport,omitempty"`
}

func (request SMBConnectionRequest) Valid() bool {
	return request.validLocation() && request.User != "" && request.Password != "" &&
		validSMBCredential(request.User, 255) && !strings.Contains(request.User, `\`) &&
		validSMBCredential(request.Password, 512) && validSMBCredential(request.Domain, 255)
}

func (request SMBConnectionRequest) validLocation() bool {
	return ValidID(request.RepositoryID) && validBackupMountHost(request.Host) &&
		len(request.Share) <= 255 && validSMBPath(request.Share) && !strings.Contains(request.Share, "/") &&
		(request.Subdirectory == "" || validSMBPath(request.Subdirectory)) &&
		slices.Contains([]string{"3.0", "3.02", "3.1.1"}, request.Version)
}

func validSMBCredential(value string, maxLength int) bool {
	return len(value) <= maxLength && value == strings.TrimLeftFunc(value, unicode.IsSpace) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

func validSMBPath(value string) bool {
	if len(value) > 2048 || value == "." || !fs.ValidPath(value) || strings.ContainsAny(value, `\:*?"<>|`) ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment != strings.TrimSpace(segment) || strings.HasSuffix(segment, ".") {
			return false
		}
	}
	return true
}

func (request SMBConnectionRequest) source() string {
	return "//" + backupMountServer(request.Host) + "/" + request.Share
}

func (request *SMBConnectionRequest) Clear() { request.Password = "" }

type SMBRegistrationRequest struct {
	SMBConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request SMBRegistrationRequest) Valid() bool {
	return request.SMBConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024
}

func (request *SMBRegistrationRequest) Clear() {
	request.SMBConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}
