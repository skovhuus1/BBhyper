package storage

import (
	"errors"
	"path/filepath"
	"regexp"
)

const LocalVMSystemDirectory = ".bbhyper-vm-system-disks"
const ManagedMediaDirectory = "/var/lib/bbhyper/content/iso"

func ManagedISOStorePath(id string) string {
	return filepath.Join(ManagedMediaDirectory, ".datastores", id)
}

type LocalISOStore struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Backing   *BlockBacking `json:"backing,omitempty"`
	FreeBytes uint64        `json:"freeBytes"`
}

func (store LocalISOStore) Valid() bool {
	return localDatastoreUUID.MatchString(store.ID) && localDatastoreName.MatchString(store.Name) &&
		(store.Backing == nil || store.Backing.Valid())
}

var (
	ErrLocalDatastoreUnsupported  = errors.New("managed local storage is unavailable")
	ErrLocalDatastoreDiskChanged  = errors.New("the selected local disk has changed or is already in use")
	ErrLocalDatastoreUnconfirmed  = errors.New("the host could not confirm the managed local filesystem")
	ErrLocalDatastoreFormatReview = errors.New("format attempted, cannot verify an intact filesystem")
	ErrLocalDatastoreLink         = errors.New("filesystem UUID link not ready")
	ErrLocalDatastoreInUse        = errors.New("the datastore still contains data")
	ErrLocalISOStore              = errors.New("the selected datastore is unavailable for managed ISO files")
	localDatastoreName            = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,30}$`)
	localDatastoreUUID            = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// LocalDatastorePlan binds initialization to the disk revision the operator saw.
// The job ID becomes the filesystem UUID, so an interrupted request can
// recognize its own filesystem without formatting it again.
type LocalDatastorePlan struct {
	Format      string         `json:"format,omitempty"`
	ReplaceID   string         `json:"replaceId,omitempty"`
	ReplaceType string         `json:"replaceType,omitempty"`
	Name        string         `json:"name"`
	Disk        ZFSPoolDiskRef `json:"disk"`
}

func (plan LocalDatastorePlan) Valid() bool {
	if !localDatastoreName.MatchString(plan.Name) || !plan.Disk.valid() || plan.Format != "" && !supportedLocalFilesystem(plan.Format) {
		return false
	}
	if plan.ReplaceID == "" {
		return plan.ReplaceType == ""
	}
	return plan.Format != "" && localDatastoreUUID.MatchString(plan.ReplaceID) && supportedLocalFilesystem(plan.ReplaceType)
}

type LocalDatastoreFilesystem struct {
	UUID string `json:"uuid"`
	ByID string `json:"byId,omitempty"`
	Type string `json:"type,omitempty"`
}

func (source LocalDatastoreFilesystem) Valid() bool {
	return localDatastoreUUID.MatchString(source.UUID) && (source.ByID == "" || zfsDeviceLink.MatchString(source.ByID)) &&
		supportedLocalFilesystem(source.filesystemType())
}

func supportedLocalFilesystem(kind string) bool {
	return kind == "ext4" || kind == "xfs"
}

func (source LocalDatastoreFilesystem) filesystemType() string {
	if source.Type == "" {
		return "ext4"
	}
	return source.Type
}

func (source LocalDatastoreFilesystem) mountDevice() string {
	if source.ByID != "" {
		return source.ByID
	}
	return "/dev/disk/by-uuid/" + source.UUID
}

type LocalDatastore struct {
	Name string `json:"name"`
	LocalDatastoreFilesystem
	Device  string `json:"device,omitempty"`
	Parent  string `json:"parent,omitempty"`
	Mounted bool   `json:"mounted"`
}

// LocalDatastoreUsage describes a registered datastore without scanning disks.
type LocalDatastoreUsage struct {
	ID, Name, Filesystem string
	VMStoreID            string
	Backing              *BlockBacking
	DeviceNumber         string
	MountID              uint64
	Used, Total, Free    *int64
}

func (store LocalDatastore) Valid() bool {
	return localDatastoreName.MatchString(store.Name) && store.LocalDatastoreFilesystem.Valid() &&
		(store.Device == "" || zfsKernelDevice.MatchString(store.Device)) &&
		(store.Parent == "" || zfsKernelDevice.MatchString(store.Parent) && store.Parent != store.Device)
}

type LocalDatastoreChange struct {
	Format      string         `json:"format,omitempty"`
	ReplaceID   string         `json:"replaceId,omitempty"`
	ReplaceType string         `json:"replaceType,omitempty"`
	Name        string         `json:"name"`
	Disk        ZFSPoolDiskRef `json:"disk,omitempty"`
	ImportID    string         `json:"importId,omitempty"`
	DetachID    string         `json:"detachId,omitempty"`
}

func (change LocalDatastoreChange) Plan() LocalDatastorePlan {
	return LocalDatastorePlan{Name: change.Name, Disk: change.Disk, Format: change.Format, ReplaceID: change.ReplaceID, ReplaceType: change.ReplaceType}
}
func (change LocalDatastoreChange) Confirmation() string {
	if change.ReplaceID != "" {
		return "SLET " + change.ReplaceID + " " + change.Name + " " + change.Format
	}
	return change.Name
}
func (change LocalDatastoreChange) Valid() bool {
	if change.ImportID == "" && change.DetachID == "" {
		return change.Plan().Valid()
	}
	if change.Format != "" || change.ReplaceID != "" || change.ReplaceType != "" {
		return false
	}
	if !localDatastoreName.MatchString(change.Name) {
		return false
	}
	if change.DetachID != "" {
		return change.ImportID == "" && localDatastoreUUID.MatchString(change.DetachID) && change.Disk == (ZFSPoolDiskRef{})
	}
	return change.Disk.valid() && (change.ImportID == "" || localDatastoreUUID.MatchString(change.ImportID))
}

type LocalDatastoreImport struct {
	ReformatDisk *ZFSPoolDiskRef `json:"reformatDisk,omitempty"`
	ZFSPoolDiskRef
	LocalDatastoreFilesystem
	Device    string `json:"device"`
	Parent    string `json:"parent,omitempty"`
	SizeBytes uint64 `json:"sizeBytes"`
}

func (candidate LocalDatastoreImport) Valid() bool {
	return (candidate.ReformatDisk == nil || candidate.Parent == "" && candidate.ReformatDisk.valid()) && candidate.ZFSPoolDiskRef.valid() && candidate.LocalDatastoreFilesystem.Valid() &&
		zfsKernelDevice.MatchString(candidate.Device) && candidate.SizeBytes > 0 &&
		(candidate.Parent == "" || zfsKernelDevice.MatchString(candidate.Parent) && candidate.Parent != candidate.Device)
}

type LocalDatastoreInventory struct {
	XFSFormat bool `json:"xfsFormat,omitempty"`
	ZFSPoolCandidates
	Datastores []LocalDatastore       `json:"datastores"`
	Importable []LocalDatastoreImport `json:"importable,omitempty"`
}

func (inventory LocalDatastoreInventory) Valid() bool {
	if !inventory.ZFSPoolCandidates.valid(false) || inventory.Datastores == nil {
		return false
	}
	seen := make(map[string]bool, len(inventory.Datastores))
	for _, store := range inventory.Datastores {
		if !store.Valid() || seen[store.Name] {
			return false
		}
		seen[store.Name] = true
	}
	seen = make(map[string]bool, len(inventory.Importable))
	for _, candidate := range inventory.Importable {
		if !candidate.Valid() || seen[candidate.UUID] {
			return false
		}
		seen[candidate.UUID] = true
	}
	return true
}
