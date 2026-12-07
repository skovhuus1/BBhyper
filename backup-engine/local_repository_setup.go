package backup

import (
	"errors"
	"io/fs"
	"strings"
	"unicode"
)

const LocalRepositoryRequestLimit = 12 << 10
const localBackupRoot = "/var/lib/bbhyper/backups"
const localBackupVolumes = "/mnt/bbhyper-backup-volumes"

var ErrLocalBackupStorage = errors.New("the selected local backup storage is unavailable or has changed")

type LocalBackupStorage struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	CapacityBytes uint64 `json:"capacityBytes"`
	FreeBytes     uint64 `json:"freeBytes"`
	ExternalDrive bool   `json:"externalDrive,omitempty"`
}

func (item LocalBackupStorage) Valid() bool {
	return ValidID(item.ID) && validRepositoryName(item.Name) && item.CapacityBytes > 0 && item.FreeBytes <= item.CapacityBytes
}

type LocalRepositoryRequest struct {
	RepositoryID  string `json:"repositoryId"`
	StorageID     string `json:"storageId"`
	Directory     string `json:"directory"`
	MaximumBytes  uint64 `json:"maximumBytes,omitempty"`
	ExternalDrive bool   `json:"externalDrive,omitempty"`
}

func (request LocalRepositoryRequest) Valid() bool {
	if !ValidID(request.RepositoryID) || !ValidID(request.StorageID) || request.MaximumBytes > maximumRepositoryCapacity ||
		len(request.Directory) > 1024 || request.Directory == "." || !fs.ValidPath(request.Directory) ||
		strings.ContainsRune(request.Directory, '\\') || strings.IndexFunc(request.Directory, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(request.Directory, "/") {
		if len(part) > 255 || strings.HasPrefix(part, ".") || part != strings.TrimSpace(part) {
			return false
		}
	}
	return true
}

type LocalRepositoryRegistration struct {
	LocalRepositoryRequest
	Name string `json:"name"`
}

func (request LocalRepositoryRegistration) Valid() bool {
	return request.LocalRepositoryRequest.Valid() && validRepositoryName(request.Name)
}

type LocalRepositoryCheck struct {
	Ready          bool   `json:"ready"`
	ProbeCleaned   bool   `json:"probeCleaned"`
	AvailableBytes uint64 `json:"availableBytes"`
}
