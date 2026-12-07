package backup

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"virtualization-platform/network-engine"
)

const ManagedRepositoriesDir = "/etc/bbhyper/backup-repositories"

var ErrManagedRepository = errors.New("the registered backup repository is unavailable or has a different identity")

type ManagedRepository struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Path               string `json:"path"`
	StorageFingerprint string `json:"storageFingerprint,omitempty"`
	ExternalDrive      bool   `json:"externalDrive,omitempty"`
}

type RepositorySummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind,omitempty"`
	Available     bool   `json:"available"`
	FormatVersion int    `json:"formatVersion,omitempty"`
	CapacityBytes uint64 `json:"capacityBytes,omitempty"`
	FreeBytes     uint64 `json:"freeBytes,omitempty"`
	ExternalDrive bool   `json:"externalDrive,omitempty"`
}

type PointSummary struct {
	ID                        string                `json:"id"`
	VMID                      string                `json:"vmId,omitempty"`
	VMName                    string                `json:"vmName,omitempty"`
	CreatedAt                 *time.Time            `json:"createdAt,omitempty"`
	ManifestSHA256            string                `json:"manifestSha256,omitempty"`
	VirtualBytes              uint64                `json:"virtualBytes,omitempty"`
	Mode                      string                `json:"mode,omitempty"`
	Readable                  bool                  `json:"readable"`
	AdditionalNetworkAdapters []PointNetworkAdapter `json:"additionalNetworkAdapters,omitempty"`
	DataDisks                 []PointDataDisk       `json:"dataDisks,omitempty"`
	DataDiskMetadataInvalid   bool                  `json:"dataDiskMetadataInvalid,omitempty"`
}

type PointNetworkAdapter struct {
	Slot uint8  `json:"slot"`
	VLAN uint16 `json:"vlan"`
}

func validPointNetworkAdapters(adapters []PointNetworkAdapter) bool {
	var previous uint8
	for _, adapter := range adapters {
		if adapter.Slot <= previous || adapter.Slot > network.MaxAdditionalNetworkAdapterSlot ||
			adapter.VLAN > network.MaxVLAN {
			return false
		}
		previous = adapter.Slot
	}
	return true
}

type CatalogQuery struct {
	RepositoryID string `json:"repositoryId,omitempty"`
	PointID      string `json:"pointId,omitempty"`
	VMID         string `json:"vmId,omitempty"`
	Offset       int    `json:"offset,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

func (q CatalogQuery) Valid() bool {
	if q.RepositoryID == "" {
		return q.PointID == "" && q.VMID == "" && q.Offset == 0 && q.Limit == 0
	}
	return ValidID(q.RepositoryID) && (q.PointID == "" || ValidID(q.PointID)) &&
		(q.VMID == "" || (ValidID(q.VMID) && q.PointID == "")) &&
		q.Offset >= 0 && q.Offset <= 1_000_000 && q.Limit >= 1 && q.Limit <= 100
}

type Catalog struct {
	RepositoryID string              `json:"repositoryId,omitempty"`
	PointID      string              `json:"pointId,omitempty"`
	Repositories []RepositorySummary `json:"repositories"`
	Points       []PointSummary      `json:"points"`
	Reports      []CatalogReport     `json:"reports"`
	NextOffset   *int                `json:"nextOffset,omitempty"`
}

type CatalogReport struct {
	ID                      string    `json:"id"`
	StartedAt               time.Time `json:"startedAt"`
	FinishedAt              time.Time `json:"finishedAt"`
	BackupCompleted         bool      `json:"backupCompleted"`
	IntegrityVerified       bool      `json:"integrityVerified"`
	BootVerified            bool      `json:"bootVerified"`
	GuestAgentVerified      bool      `json:"guestAgentVerified"`
	RestoreTested           bool      `json:"restoreTested"`
	ApplicationHealthStatus string    `json:"applicationHealthStatus"`
	CleanupCompleted        bool      `json:"cleanupCompleted"`
	Failed                  bool      `json:"failed"`
}

func (c Catalog) Valid(q CatalogQuery) bool {
	if !q.Valid() || c.RepositoryID != q.RepositoryID || c.PointID != q.PointID ||
		(c.NextOffset != nil && (*c.NextOffset != q.Offset+q.Limit || q.RepositoryID == "")) {
		return false
	}
	switch {
	case q.RepositoryID == "":
		return c.Repositories != nil && len(c.Points) == 0 && len(c.Reports) == 0 &&
			validCatalogIDs(c.Repositories, func(item RepositorySummary) (string, bool) {
				return item.ID, validRepositoryName(item.Name) && (item.Kind == "" || item.Kind == "sftp" || item.Kind == "nfs" || item.Kind == "smb" || item.Kind == "s3" || item.Kind == "webdav" || item.Kind == "ftps" || item.Kind == "rsync" || item.Kind == "bbhyper") &&
					(item.Kind == "" || (!item.ExternalDrive && item.CapacityBytes == 0 && item.FreeBytes == 0)) &&
					((item.Available && item.FormatVersion == Version) ||
						(!item.Available && item.FormatVersion == 0 && item.CapacityBytes == 0 && item.FreeBytes == 0)) &&
					item.FreeBytes <= item.CapacityBytes
			})
	case q.PointID == "":
		return c.Points != nil && len(c.Points) <= q.Limit && len(c.Repositories) == 0 && len(c.Reports) == 0 &&
			validCatalogIDs(c.Points, func(item PointSummary) (string, bool) {
				if q.VMID != "" && (!item.Readable || item.VMID != q.VMID) {
					return item.ID, false
				}
				if !item.Readable {
					return item.ID, item.VMID == "" && item.VMName == "" && item.CreatedAt == nil &&
						item.ManifestSHA256 == "" && item.VirtualBytes == 0 && item.Mode == "" && len(item.AdditionalNetworkAdapters) == 0 &&
						len(item.DataDisks) == 0 && !item.DataDiskMetadataInvalid
				}
				return item.ID, ValidID(item.VMID) && item.CreatedAt != nil && !item.CreatedAt.IsZero() &&
					digestPattern.MatchString(item.ManifestSHA256) && item.VirtualBytes != 0 && len(item.VMName) <= 1024 &&
					(item.Mode == "" || item.Mode == FullDiskBackup || item.Mode == IncrementalDiskBackup) &&
					validPointNetworkAdapters(item.AdditionalNetworkAdapters) &&
					(!item.DataDiskMetadataInvalid || len(item.DataDisks) == 0) && validPointDataDisks(item.VMID, item.DataDisks)
			})
	default:
		return c.Reports != nil && len(c.Reports) <= q.Limit && len(c.Repositories) == 0 && len(c.Points) == 0 &&
			validCatalogIDs(c.Reports, func(item CatalogReport) (string, bool) {
				return item.ID, !item.StartedAt.IsZero() && !item.FinishedAt.Before(item.StartedAt) &&
					(item.ApplicationHealthStatus == "not-run" || item.ApplicationHealthStatus == "passed" ||
						item.ApplicationHealthStatus == "failed") &&
					(!item.RestoreTested || (item.IntegrityVerified && item.BootVerified && item.GuestAgentVerified))
			})
	}
}

func validCatalogIDs[T any](items []T, inspect func(T) (string, bool)) bool {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		id, valid := inspect(item)
		if !valid || !ValidID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func validRepositoryName(name string) bool {
	return name != "" && len(name) <= 160 && strings.TrimSpace(name) == name && utf8.ValidString(name) &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}
