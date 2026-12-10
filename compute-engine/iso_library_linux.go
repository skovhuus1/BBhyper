package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

func configuredISOStores(filename string) ([]ISOStore, error) {
	fd, err := unix.Open(filename, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return readISOStores(strings.NewReader("[]"))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: open storage configuration: %v", ErrISOStore, err)
	}
	file := os.NewFile(uintptr(fd), filename)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, fmt.Errorf("%w: inspect storage configuration: %v", ErrISOStore, err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != 0 ||
		info.Mode&0022 != 0 || info.Mode&0004 == 0 || info.Size <= 0 || info.Size > 64*1024 {
		return nil, fmt.Errorf("%w: invalid storage configuration ownership, mode or size", ErrISOStore)
	}
	return readISOStores(file)
}

func BrowseISO(ctx context.Context, request ISOLibraryRequest) (ISOLibraryResult, error) {
	if !request.Valid() {
		return ISOLibraryResult{}, ErrISOSelection
	}
	stores, err := configuredISOStores(ISOStoresFile)
	if err != nil {
		return ISOLibraryResult{}, err
	}
	mounted, _ := storage.LocalISOStores()
	for _, item := range mounted {
		dir, err := storage.OpenLocalISOStore(item.ID)
		if err == nil {
			dir.Close()
			stores = append(stores, mountedISOStore(item.ID, item.Name))
		}
	}
	return browseISOStores(ctx, stores, request)
}

func browseISOStores(ctx context.Context, stores []ISOStore, request ISOLibraryRequest) (ISOLibraryResult, error) {
	var result ISOLibraryResult
	if request.Reference != (ExternalISO{}) {
		store, err := findISOStore(stores, request.Reference.Store)
		if err != nil {
			return result, err
		}
		return resolveISOEntry(store, request.Reference.Path, request.Reference.Revision)
	}
	if request.FilePath != "" {
		var store ISOStore
		var relative string
		for _, candidate := range stores {
			rel, inStore := strings.CutPrefix(request.FilePath, candidate.Directory+"/")
			if inStore && len(candidate.Directory) > len(store.Directory) {
				store, relative = candidate, rel
			}
		}
		if !validISORelativePath(relative) {
			return result, ErrISOSelection
		}
		return resolveISOEntry(store, relative, "")
	}
	if request.Store == "" {
		for _, store := range stores {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			directory, err := openISODirectory(store, "")
			if err == nil {
				directory.Close()
			}
			result.Stores = append(result.Stores, ISOStoreStatus{ISOStore: store, Available: err == nil})
		}
		return result, nil
	}
	store, err := findISOStore(stores, request.Store)
	if err != nil {
		return result, err
	}
	directory, err := openISODirectory(store, request.Folder)
	if err != nil {
		return result, err
	}
	defer directory.Close()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return result, ErrISOFile
	}
	slices.Sort(names)
	filter := strings.ToLower(request.Filter)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if name <= request.After || !validISOComponent(name) || !strings.Contains(strings.ToLower(name), filter) {
			continue
		}
		relative := path.Join(request.Folder, name)
		if !validISORelativePath(relative) {
			continue
		}
		var info unix.Stat_t
		if unix.Fstatat(int(directory.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		var entry ISOEntry
		switch {
		case info.Mode&unix.S_IFMT == unix.S_IFDIR:
			entry = ISOEntry{Name: name, Path: relative, Directory: true}
		case info.Mode&unix.S_IFMT == unix.S_IFREG && info.Size > 0 && isoExtension(name):
			entry = externalISOEntry(store, relative, info)
		default:
			continue
		}
		if len(result.Entries) == isoPageSize {
			result.Next = result.Entries[len(result.Entries)-1].Name
			break
		}
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

func resolveISOEntry(store ISOStore, relative, revision string) (ISOLibraryResult, error) {
	file, entry, err := openISOFromStore(store, relative, revision)
	if err != nil {
		return ISOLibraryResult{}, err
	}
	file.Close()
	return ISOLibraryResult{File: &entry}, nil
}

func findISOStore(stores []ISOStore, id string) (ISOStore, error) {
	for _, store := range stores {
		if store.ID == id {
			return store, nil
		}
	}
	return ISOStore{}, ErrISOStore
}

func openISODirectory(store ISOStore, folder string) (*os.File, error) {
	if id, ok := managedISOStoreID(store.ID); ok {
		root, err := storage.OpenLocalISOStore(id)
		if err != nil {
			return nil, errors.Join(ErrISOStore, err)
		}
		return openISOFolder(root, folder)
	}
	filesystem, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: open filesystem root: %v", ErrISOStore, err)
	}
	defer unix.Close(filesystem)
	fd, err := openISOPath(filesystem, strings.TrimPrefix(store.Directory, "/"), unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, fmt.Errorf("%w: open directory for storage %q: %v", ErrISOStore, store.ID, err)
	}
	root := os.NewFile(uintptr(fd), store.Directory)
	return openISOFolder(root, folder)
}

func openISOFolder(root *os.File, folder string) (*os.File, error) {
	if folder == "" {
		return root, nil
	}
	defer root.Close()
	fd, err := openISOPath(int(root.Fd()), folder, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, ErrISOFile
	}
	return os.NewFile(uintptr(fd), folder), nil
}

func openISOPath(directory int, relative string, flags int) (int, error) {
	fd, err := unix.Openat2(directory, relative, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if !errors.Is(err, unix.ENOSYS) {
		return fd, err
	}
	// systemd's DynamicUser enables RestrictSUIDSGID, which blocks openat2.
	return openISOComponents(directory, relative, flags)
}

func openISOComponents(directory int, relative string, flags int) (int, error) {
	if !validISORelativePath(relative) {
		return -1, unix.EINVAL
	}
	parent := directory
	for {
		component, remaining, more := strings.Cut(relative, "/")
		openFlags := flags
		if more {
			openFlags = unix.O_PATH | unix.O_DIRECTORY
		}
		fd, err := unix.Openat(parent, component, openFlags|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if parent != directory {
			unix.Close(parent)
		}
		if err != nil {
			return -1, err
		}
		if !more {
			if flags&unix.O_PATH != 0 {
				// With O_PATH, O_NOFOLLOW can return a descriptor to a symlink.
				var info unix.Stat_t
				if err := unix.Fstat(fd, &info); err != nil {
					unix.Close(fd)
					return -1, err
				}
				if info.Mode&unix.S_IFMT == unix.S_IFLNK {
					unix.Close(fd)
					return -1, unix.ELOOP
				}
			}
			return fd, nil
		}
		parent, relative = fd, remaining
	}
}

func OpenExternalISO(reference ExternalISO) (*os.File, error) {
	if !reference.Valid() {
		return nil, ErrISOSelection
	}
	store, err := lookupISOStore(reference.Store)
	if err != nil {
		return nil, err
	}
	file, _, err := openISOFromStore(store, reference.Path, reference.Revision)
	return file, err
}

func lookupISOStore(id string) (ISOStore, error) {
	if storageID, ok := managedISOStoreID(id); ok {
		return mountedISOStore(storageID, ""), nil
	}
	stores, err := configuredISOStores(ISOStoresFile)
	if err != nil {
		return ISOStore{}, err
	}
	return findISOStore(stores, id)
}

func openISOFromStore(store ISOStore, relative, revision string) (*os.File, ISOEntry, error) {
	if !validISORelativePath(relative) || !isoExtension(relative) {
		return nil, ISOEntry{}, ErrISOSelection
	}
	directory, err := openISODirectory(store, "")
	if err != nil {
		return nil, ISOEntry{}, err
	}
	defer directory.Close()
	fd, err := openISOPath(int(directory.Fd()), relative, unix.O_PATH)
	if err != nil {
		return nil, ISOEntry{}, ErrISOFile
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if unix.Fstat(fd, &info) != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Size <= 0 {
		return nil, ISOEntry{}, ErrISOFile
	}
	entry := externalISOEntry(store, relative, info)
	if revision != "" && entry.ISO.Revision != revision {
		return nil, ISOEntry{}, ErrISORevision
	}
	// Reopen the pinned inode only after identifying it as a regular file.
	readFD, err := unix.Open("/proc/self/fd/"+strconv.Itoa(fd), unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ISOEntry{}, ErrISOFile
	}
	file := os.NewFile(uintptr(readFD), relative)
	if !ValidISOImage(file, entry.Bytes) {
		file.Close()
		return nil, ISOEntry{}, ErrISOFileFormat
	}
	if unix.Fstat(readFD, &info) != nil || entry.ISO.Revision != externalISOEntry(store, relative, info).ISO.Revision {
		file.Close()
		return nil, ISOEntry{}, ErrISORevision
	}
	return file, entry, nil
}

func externalISOEntry(store ISOStore, relative string, info unix.Stat_t) ISOEntry {
	revision := sha256.New()
	io.WriteString(revision, store.ID+"\x00"+store.Directory+"\x00"+relative+"\x00")
	fmt.Fprintf(revision, "%d/%d/%d/%d/%d/%d",
		info.Ino, info.Size, info.Mtim.Sec, info.Mtim.Nsec, info.Ctim.Sec, info.Ctim.Nsec)
	return ISOEntry{Name: path.Base(relative), Path: relative, Bytes: info.Size,
		Modified: time.Unix(info.Mtim.Sec, info.Mtim.Nsec).UTC().Format(time.RFC3339Nano),
		ISO:      ExternalISO{Store: store.ID, Path: relative, Revision: fmt.Sprintf("%x", revision.Sum(nil))}}
}
