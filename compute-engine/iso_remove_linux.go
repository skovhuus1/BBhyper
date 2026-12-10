//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// RemoveLibraryISO only unlinks the selected revision in the managed library.
func RemoveLibraryISO(ctx context.Context, ref ExternalISO, checkReferences func(os.FileInfo) error) (bool, error) {
	if id, ok := managedISOStoreID(ref.Store); ok {
		return removeLibraryISO(ctx, mountedISOStore(id, ""), ref, checkReferences)
	}
	return removeLibraryISO(ctx, ISOStore{ID: "library", Directory: MediaDir}, ref, checkReferences)
}

func removeLibraryISO(ctx context.Context, store ISOStore, ref ExternalISO, checkReferences func(os.FileInfo) error) (bool, error) {
	if !ref.Removable() {
		return false, ErrISOSelection
	}
	dir, err := openISODirectory(store, "")
	if err != nil {
		return false, err
	}
	defer dir.Close()
	directory := int(dir.Fd())
	var root unix.Stat_t
	if unix.Fstat(directory, &root) != nil || root.Uid != uint32(os.Geteuid()) || root.Mode&0022 != 0 {
		return false, ErrISOStore
	}
	var selected unix.Stat_t
	err = unix.Fstatat(directory, ref.Path, &selected, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, dir.Sync()
	}
	if err != nil {
		return false, err
	}
	matches := func(info unix.Stat_t) bool {
		return info.Mode&unix.S_IFMT == unix.S_IFREG && info.Dev == selected.Dev &&
			externalISOEntry(store, ref.Path, info).ISO == ref
	}
	if !matches(selected) {
		return false, ErrISORevision
	}
	fd, err := openISOPath(directory, ref.Path, unix.O_PATH)
	if err != nil {
		return false, ErrISORevision
	}
	file := os.NewFile(uintptr(fd), ref.Path)
	defer file.Close()
	var opened unix.Stat_t
	if unix.Fstat(fd, &opened) != nil || !matches(opened) {
		return false, ErrISORevision
	}
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if err := checkReferences(info); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var current unix.Stat_t
	if unix.Fstatat(directory, ref.Path, &current, unix.AT_SYMLINK_NOFOLLOW) != nil || !matches(current) {
		return false, ErrISORevision
	}
	if err := unix.Unlinkat(directory, ref.Path, 0); err != nil {
		return false, err
	}
	return true, dir.Sync()
}
