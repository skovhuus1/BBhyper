package backup

import (
	"errors"
	"path"
	"strings"
	"unicode"
)

const FTPSConnectionRequestLimit = 96 << 10

var ErrFTPSRepository = errors.New("invalid or unavailable BBHyper FTPS repository")
var ErrFTPSPublication = errors.New("the FTPS repository cannot publish without overwriting an existing file")

type FTPSLocation struct {
	Host      string `json:"host"`
	Port      uint16 `json:"port"`
	Mode      string `json:"mode"`
	Directory string `json:"directory"`
}

func (location FTPSLocation) valid() bool {
	return validBackupMountHost(location.Host) && location.Port != 0 &&
		(location.Mode == "explicit" || location.Mode == "implicit") &&
		path.IsAbs(location.Directory) && path.Clean(location.Directory) == location.Directory &&
		len(location.Directory) <= 2048 && strings.IndexFunc(location.Directory, unicode.IsControl) < 0
}

type FTPSConnectionRequest struct {
	RepositoryID string `json:"repositoryId"`
	FTPSLocation
	Username             string `json:"username"`
	Password             string `json:"password"`
	CertificateAuthority string `json:"certificateAuthority,omitempty"`
}

func validFTPSCredentials(username, password string) bool {
	return username != "" && len(username) <= 255 && strings.IndexFunc(username, unicode.IsControl) < 0 &&
		password != "" && len(password) <= 4096 && strings.IndexFunc(password, unicode.IsControl) < 0
}

func (request FTPSConnectionRequest) Valid() bool {
	return ValidID(request.RepositoryID) && request.FTPSLocation.valid() &&
		validFTPSCredentials(request.Username, request.Password) && len(request.CertificateAuthority) <= 64<<10
}

func (request *FTPSConnectionRequest) Clear() { request.Password = "" }

type FTPSRegistrationRequest struct {
	FTPSConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request FTPSRegistrationRequest) Valid() bool {
	return request.FTPSConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		request.RecoveryIdentity != "" && len(request.RecoveryIdentity) <= 1024
}

func (request *FTPSRegistrationRequest) Clear() {
	request.FTPSConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}

type FTPSRepositoryCheck struct {
	Ready        bool `json:"ready"`
	ProbeCleaned bool `json:"probeCleaned"`
}
