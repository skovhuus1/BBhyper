package backup

import (
	"encoding/base64"
	"errors"
	"net"
	"path"
	"strings"
	"unicode"
)

const SFTPConnectionRequestLimit = 96 << 10

var ErrSFTPHostKey = errors.New("SFTP server SSH fingerprint does not match")
var ErrSFTPStorage = errors.New("SFTP server must support hardlink and fsync extensions")
var ErrSFTPRepository = errors.New("invalid or uninitialized BBHyper SFTP repository")

type SFTPConnectionRequest struct {
	RepositoryID    string `json:"repositoryId"`
	Host            string `json:"host"`
	Port            uint16 `json:"port"`
	User            string `json:"user"`
	RemotePath      string `json:"remotePath"`
	HostFingerprint string `json:"hostFingerprint"`
	Password        string `json:"password,omitempty"`
	PrivateKey      string `json:"privateKey,omitempty"`
	BandwidthKiBps  uint32 `json:"bandwidthKiBps,omitempty"`
	ProbeHostKey    bool   `json:"probeHostKey,omitempty"`
}

func (request SFTPConnectionRequest) validLocation() bool {
	return ValidID(request.RepositoryID) && request.validHost() &&
		request.User != "" && len(request.User) <= 255 && strings.IndexFunc(request.User, unicode.IsControl) < 0 &&
		path.IsAbs(request.RemotePath) && path.Clean(request.RemotePath) == request.RemotePath && len(request.RemotePath) <= 2048 &&
		strings.IndexFunc(request.RemotePath, unicode.IsControl) < 0 && validBackupSSHFingerprint(request.HostFingerprint)
}

func validBackupSSHFingerprint(value string) bool {
	fingerprint, ok := strings.CutPrefix(value, "SHA256:")
	sum, err := base64.RawStdEncoding.Strict().DecodeString(fingerprint)
	return ok && err == nil && len(sum) == 32
}

func (request SFTPConnectionRequest) validHost() bool {
	return request.Port != 0 && request.Host != "" && len(request.Host) <= 253 &&
		(net.ParseIP(request.Host) != nil || !strings.ContainsAny(request.Host, ":/[]%")) &&
		strings.IndexFunc(request.Host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func (request SFTPConnectionRequest) ValidTest() bool {
	if request.ProbeHostKey {
		return request == (SFTPConnectionRequest{Host: request.Host, Port: request.Port, ProbeHostKey: true}) && request.validHost()
	}
	return request.Valid()
}

func (request SFTPConnectionRequest) Valid() bool {
	if request.ProbeHostKey || !request.validLocation() || (request.Password == "") == (request.PrivateKey == "") {
		return false
	}
	return len(request.Password) <= 4096 && strings.IndexFunc(request.Password, unicode.IsControl) < 0 && len(request.PrivateKey) <= 64<<10
}

func (request *SFTPConnectionRequest) Clear() { request.Password, request.PrivateKey = "", "" }

type SFTPRegistrationRequest struct {
	SFTPConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request SFTPRegistrationRequest) Valid() bool {
	return request.SFTPConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024
}

func (request *SFTPRegistrationRequest) Clear() {
	request.SFTPConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}

type SFTPRepositoryCheck struct {
	Ready            bool    `json:"ready"`
	ProbeCleaned     bool    `json:"probeCleaned"`
	AvailableBytes   *uint64 `json:"availableBytes,omitempty"`
	HostFingerprint  string  `json:"hostFingerprint,omitempty"`
	HostKeyAlgorithm string  `json:"hostKeyAlgorithm,omitempty"`
}

func (check SFTPRepositoryCheck) ValidHostKeyProbe() bool {
	return !check.Ready && !check.ProbeCleaned && check.AvailableBytes == nil &&
		validBackupSSHFingerprint(check.HostFingerprint) && check.HostKeyAlgorithm != "" &&
		len(check.HostKeyAlgorithm) <= 255 && strings.IndexFunc(check.HostKeyAlgorithm, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}
