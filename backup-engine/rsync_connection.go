package backup

import "errors"

const RsyncConnectionRequestLimit = SFTPConnectionRequestLimit

var ErrRsyncHostKey = errors.New("rsync server SSH fingerprint does not match")
var ErrRsyncRepository = errors.New("invalid or unavailable BBHyper rsync repository")
var ErrRsyncPublication = errors.New("the rsync destination cannot publish safely")

// Rsync uses the same SSH address, credential and fingerprint fields as SFTP.
type RsyncConnectionRequest SFTPConnectionRequest

func (request RsyncConnectionRequest) Valid() bool     { return SFTPConnectionRequest(request).Valid() }
func (request RsyncConnectionRequest) ValidTest() bool { return SFTPConnectionRequest(request).ValidTest() }

func (request *RsyncConnectionRequest) Clear() { request.Password, request.PrivateKey = "", "" }

type RsyncRegistrationRequest struct {
	RsyncConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request RsyncRegistrationRequest) Valid() bool {
	return request.RsyncConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		request.RecoveryIdentity != "" && len(request.RecoveryIdentity) <= 1024
}

func (request *RsyncRegistrationRequest) Clear() {
	request.RsyncConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}

type RsyncRepositoryCheck = SFTPRepositoryCheck
