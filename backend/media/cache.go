package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type CacheReference struct {
	ID        string `json:"id"`
	SHA256    string `json:"sha256"`
	StorageID string `json:"storageId,omitempty"`
}

func (r CacheReference) Valid() bool {
	return compute.ValidID(r.ID) && ValidChecksum(r.SHA256) && (r.StorageID == "" || compute.ValidID(r.StorageID))
}

func (r CacheReference) PinIn(directory string) error {
	if r.StorageID != "" {
		store, closeTarget, err := storage.OpenLocalISOStoreForWrite(r.StorageID)
		if err != nil {
			return Error{Code: "iso_storage_unavailable"}
		}
		defer closeTarget()
		directory = openedDirectoryPath(store)
	}
	return r.Pin(filepath.Join(directory, compute.MediaCacheName, r.SHA256+".iso"))
}

func (r CacheReference) Matches(path string) bool {
	if !r.Valid() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	id, _ := ownedCache(file, r.SHA256)
	return id == r.ID
}

// Pin records an explicit request to retain this precise cache object.
func (r CacheReference) Pin(path string) error {
	if !r.Valid() {
		return Error{Code: "invalid_iso"}
	}
	entry, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !entry.Mode().IsRegular() {
		return Error{Code: "iso_conflict"}
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return err
	}
	id, _ := ownedCache(file, r.SHA256)
	if !os.SameFile(entry, actual) || id != r.ID {
		return Error{Code: "iso_conflict"}
	}
	return pinOwnedCache(file)
}

type CacheDisposition string

// WithLibraryDeletion excludes downloads and uploads while a permanent entry is removed.
func (d *Downloader) WithLibraryDeletion(remove func() error) error {
	if !d.download.TryLock() {
		return Error{Code: "host_busy"}
	}
	defer d.download.Unlock()
	if !d.upload.TryLock() {
		return Error{Code: "host_busy"}
	}
	defer d.upload.Unlock()
	return remove()
}

const (
	CacheRemoved  CacheDisposition = "removed"
	CacheAbsent   CacheDisposition = "absent"
	CacheInUse    CacheDisposition = "in_use"
	CacheRetained CacheDisposition = "retained"
)

// CleanupCache releases one recorded generation after the caller verifies VM references.
// The download mutex prevents a simultaneous reuse or promotion.
func (d *Downloader) CleanupCache(ctx context.Context, ref CacheReference,
	checkVMs func() (CacheDisposition, error),
) (CacheDisposition, error) {
	if !ref.Valid() {
		return "", Error{Code: "invalid_iso"}
	}
	if !d.download.TryLock() {
		return "", Error{Code: "host_busy"}
	}
	defer d.download.Unlock()
	directory := d.directory
	if ref.StorageID != "" {
		store, closeTarget, err := storage.OpenLocalISOStoreForWrite(ref.StorageID)
		if err != nil {
			return "", Error{Code: "iso_storage_unavailable"}
		}
		defer closeTarget()
		directory = openedDirectoryPath(store)
	}
	parent, err := os.OpenRoot(directory)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	entry, err := parent.Lstat(compute.MediaCacheName)
	if errors.Is(err, os.ErrNotExist) {
		return CacheAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if !entry.IsDir() || entry.Mode().Perm()&0022 != 0 {
		return CacheRetained, nil
	}
	root, err := parent.OpenRoot(compute.MediaCacheName)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(entry, opened) {
		return "", errors.New("ISO cache directory changed")
	}
	return releaseCacheISO(ctx, root, ref, checkVMs)
}

func releaseCacheISO(ctx context.Context, root *os.Root, ref CacheReference,
	checkVMs func() (CacheDisposition, error),
) (CacheDisposition, error) {
	name := ref.SHA256 + ".iso"
	entry, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return CacheAbsent, syncCacheDirectory(root)
	}
	if err != nil {
		return "", err
	}
	if !entry.Mode().IsRegular() {
		return CacheRetained, nil
	}
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(entry, opened) {
		return CacheRetained, nil
	}
	owner, removable := ownedCache(file, ref.SHA256)
	if owner != ref.ID || !removable {
		return CacheRetained, nil
	}
	if state, err := checkVMs(); state != "" || err != nil {
		return state, err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	latest, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	owner, removable = ownedCache(file, ref.SHA256)
	if !latest.Mode().IsRegular() || !os.SameFile(opened, latest) || owner != ref.ID || !removable {
		return CacheRetained, nil
	}
	if err := root.Remove(name); err != nil {
		return "", err
	}
	return CacheRemoved, syncCacheDirectory(root)
}

func syncCacheDirectory(root *os.Root) error {
	folder, err := root.Open(".")
	if err != nil {
		return err
	}
	defer folder.Close()
	return folder.Sync()
}
