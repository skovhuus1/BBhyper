package backup

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"
)

const (
	Version          = 1
	ChunkedVersion   = 2
	DiskName         = "disk.qcow2"
	DiskIndexName    = "disk.index"
	EFIName          = "efi-vars.fd"
	TPMDirectory     = "tpm"
	MaxDataDisks     = 8
	DiskChunkBytes   = 4 << 20
	diskChunkRefSize = 32
)

var (
	ErrRepository = errors.New("invalid or uninitialized BBHyper backup repository")
	ErrIntegrity  = errors.New("backup integrity check failed")
	ErrBusy       = errors.New("the local backup repository is busy")
	idPattern     = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	stateName     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)
)

type File struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Version      int             `json:"version"`
	ID           string          `json:"id"`
	VMID         string          `json:"vmId"`
	CreatedAt    time.Time       `json:"createdAt"`
	Definition   json.RawMessage `json:"definition"`
	VirtualBytes uint64          `json:"virtualBytes"`
	Files        []File          `json:"files"`
	ChunkedDisk  *ChunkedDisk    `json:"chunkedDisk,omitempty"`
}

const (
	FullDiskBackup        = "full"
	IncrementalDiskBackup = "incremental"
)

type ChunkedDisk struct {
	Mode           string `json:"mode"`
	BasePointID    string `json:"basePointId,omitempty"`
	SourceIdentity string `json:"sourceIdentity,omitempty"`
	StoredBytes    uint64 `json:"storedBytes"`
}

type RecoveryPoint struct {
	Manifest Manifest `json:"manifest"`
	SHA256   string   `json:"sha256"`
}

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidStateName(name string) bool {
	return stateName.MatchString(name) && name != "." && name != ".."
}

func DataDiskName(id string) string { return "data-" + id + ".qcow2" }

func ValidDataDiskName(name string) bool {
	id, prefixed := strings.CutPrefix(name, "data-")
	id, suffixed := strings.CutSuffix(id, ".qcow2")
	return prefixed && suffixed && ValidID(id)
}

func validFileName(name string) bool {
	if name == DiskName || name == DiskIndexName || name == EFIName || ValidDataDiskName(name) {
		return true
	}
	leaf, tpm := strings.CutPrefix(name, TPMDirectory+"/")
	return tpm && ValidStateName(leaf)
}

func (m Manifest) Valid() bool {
	if (m.Version != Version && m.Version != ChunkedVersion) || !ValidID(m.ID) || !ValidID(m.VMID) || m.CreatedAt.IsZero() ||
		m.VirtualBytes == 0 || m.VirtualBytes%512 != 0 || len(m.Definition) > 16<<10 || !json.Valid(m.Definition) ||
		len(m.Files) == 0 || len(m.Files) > 34+MaxDataDisks {
		return false
	}
	if disk := m.ChunkedDisk; disk != nil {
		if m.Version != ChunkedVersion || disk.StoredBytes == 0 || disk.StoredBytes > math.MaxInt64 ||
			(disk.SourceIdentity != "" && !digestPattern.MatchString(disk.SourceIdentity)) {
			return false
		}
		switch disk.Mode {
		case FullDiskBackup:
			if disk.BasePointID != "" {
				return false
			}
		case IncrementalDiskBackup:
			if !ValidID(disk.BasePointID) || disk.BasePointID == m.ID {
				return false
			}
		default:
			return false
		}
	}
	seen := make(map[string]bool, len(m.Files))
	var dataDisks int
	var total uint64
	if m.ChunkedDisk != nil {
		total = m.ChunkedDisk.StoredBytes
	}
	for _, file := range m.Files {
		if !validFileName(file.Name) || seen[file.Name] || file.Bytes < 0 || !digestPattern.MatchString(file.SHA256) ||
			uint64(file.Bytes) > math.MaxUint64-total {
			return false
		}
		total += uint64(file.Bytes)
		switch file.Name {
		case DiskName:
			if m.Version != Version || file.Bytes == 0 {
				return false
			}
		case DiskIndexName:
			if m.Version != ChunkedVersion || m.VirtualBytes > math.MaxInt64 || file.Bytes != diskIndexSize(m.VirtualBytes) {
				return false
			}
		default:
			if ValidDataDiskName(file.Name) {
				dataDisks++
				if file.Bytes == 0 || dataDisks > MaxDataDisks {
					return false
				}
			} else if file.Bytes > 16<<20 {
				return false
			}
		}
		seen[file.Name] = true
	}
	return seen[m.diskFileName()]
}

func (m Manifest) StoredBytes() uint64 {
	var bytes uint64
	for _, file := range m.Files {
		bytes += uint64(file.Bytes)
	}
	if m.ChunkedDisk != nil {
		bytes += m.ChunkedDisk.StoredBytes
	}
	return bytes
}

func (m Manifest) diskFileName() string {
	if m.Version == ChunkedVersion {
		return DiskIndexName
	}
	return DiskName
}

func diskIndexSize(virtualBytes uint64) int64 {
	return int64((virtualBytes+DiskChunkBytes-1)/DiskChunkBytes) * diskChunkRefSize
}
