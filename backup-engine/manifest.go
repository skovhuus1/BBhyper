package backup

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

const (
	Version      = 1
	DiskName     = "disk.qcow2"
	EFIName      = "efi-vars.fd"
	TPMDirectory = "tpm"
)

var (
	ErrRepository = errors.New("invalid or uninitialized BBHyper backup repository")
	ErrIntegrity  = errors.New("backup integrity check failed")
	ErrBusy       = errors.New("the local backup repository already has a writer")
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
}

type RecoveryPoint struct {
	Manifest Manifest `json:"manifest"`
	SHA256   string   `json:"sha256"`
}

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidStateName(name string) bool {
	return stateName.MatchString(name) && name != "." && name != ".."
}

func validFileName(name string) bool {
	if name == DiskName || name == EFIName {
		return true
	}
	leaf, tpm := strings.CutPrefix(name, TPMDirectory+"/")
	return tpm && ValidStateName(leaf)
}

func (m Manifest) Valid() bool {
	if m.Version != Version || !ValidID(m.ID) || !ValidID(m.VMID) || m.CreatedAt.IsZero() ||
		m.VirtualBytes == 0 || m.VirtualBytes%512 != 0 || len(m.Definition) > 16<<10 || !json.Valid(m.Definition) ||
		len(m.Files) == 0 || len(m.Files) > 34 {
		return false
	}
	seen := make(map[string]bool, len(m.Files))
	for _, file := range m.Files {
		if !validFileName(file.Name) || seen[file.Name] || file.Bytes < 0 ||
			!digestPattern.MatchString(file.SHA256) || (file.Name == DiskName && file.Bytes == 0) ||
			(file.Name != DiskName && file.Bytes > 16<<20) {
			return false
		}
		seen[file.Name] = true
	}
	return seen[DiskName]
}
