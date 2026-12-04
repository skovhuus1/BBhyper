package backup

import (
	"errors"
	"net/netip"
	"path"
	"slices"
	"strings"
	"unicode"
)

const NFSConnectionRequestLimit = 12 << 10

var ErrNFSConnection = errors.New("the configured NFS export could not be mounted")
var ErrMountPublication = errors.New("the backup mount failed the durable publication test")

type NFSConnectionRequest struct {
	RepositoryID string `json:"repositoryId"`
	Host         string `json:"host"`
	Export       string `json:"export"`
	Version      string `json:"version"`
	Security     string `json:"security"`
}

func (request NFSConnectionRequest) Valid() bool {
	return ValidID(request.RepositoryID) && validBackupMountHost(request.Host) &&
		path.IsAbs(request.Export) && path.Clean(request.Export) == request.Export && len(request.Export) <= 2048 &&
		request.Export == strings.TrimSpace(request.Export) && strings.IndexFunc(request.Export, unicode.IsControl) < 0 &&
		slices.Contains([]string{"4.1", "4.2"}, request.Version) &&
		slices.Contains([]string{"sys", "krb5", "krb5i", "krb5p"}, request.Security)
}

func validBackupMountHost(value string) bool {
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Zone() == ""
	}
	if len(value) == 0 || len(value) > 253 {
		return false
	}
	for label := range strings.SplitSeq(strings.TrimSuffix(value, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func (request NFSConnectionRequest) source() string {
	return backupMountServer(request.Host) + ":" + request.Export
}

func backupMountServer(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

type NFSRegistrationRequest struct {
	NFSConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request NFSRegistrationRequest) Valid() bool {
	return request.NFSConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024
}

type MountedRepositoryCheck struct {
	Ready          bool   `json:"ready"`
	ProbeCleaned   bool   `json:"probeCleaned"`
	AvailableBytes uint64 `json:"availableBytes"`
}
