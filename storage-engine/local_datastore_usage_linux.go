package storage

import (
	"errors"
	"fmt"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

func ObserveLocalDatastoreUsage() ([]LocalDatastoreUsage, error) {
	definitions, err := localDatastoreDefinitions()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Stat(localDatastoreConfig); errors.Is(statErr, os.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, err
	}
	stores := make([]LocalDatastoreUsage, 0, len(definitions))
	for _, definition := range definitions {
		stores = append(stores, observeLocalDatastore(definition))
	}
	return stores, nil
}

func observeLocalDatastore(definition localDatastoreDefinition) LocalDatastoreUsage {
	source := definition.Source
	store := LocalDatastoreUsage{ID: source.UUID, Name: definition.Name, Filesystem: source.filesystemType()}
	directory, err := openVerifiedISODataMount(definition)
	if err != nil {
		return store
	}
	defer directory.Close()
	var mount, filesystem unix.Stat_t
	if unix.Fstat(int(directory.Fd()), &mount) != nil ||
		unix.Stat("/dev/disk/by-uuid/"+source.UUID, &filesystem) != nil ||
		filesystem.Mode&unix.S_IFMT != unix.S_IFBLK || filesystem.Rdev != mount.Dev {
		return store
	}
	var fs unix.Statfs_t
	if unix.Fstatfs(int(directory.Fd()), &fs) != nil || fs.Frsize <= 0 ||
		fs.Bfree > fs.Blocks || fs.Bavail > fs.Bfree || fs.Blocks > math.MaxInt64/uint64(fs.Frsize) {
		return store
	}
	used := int64((fs.Blocks - fs.Bfree) * uint64(fs.Frsize))
	total := int64(fs.Blocks * uint64(fs.Frsize))
	free := int64(fs.Bavail * uint64(fs.Frsize))
	store.Used, store.Total, store.Free = &used, &total, &free
	store.VMStoreID = LocalMountedStorageID(directory.Name(), LocalFilesystemFingerprint(fs))
	store.Backing = blockBackingForDevice("/sys", mount.Dev)
	var identity unix.Statx_t
	// Legacy mount IDs can be reused immediately after an unmount.
	if unix.Statx(int(directory.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID_UNIQUE, &identity) == nil &&
		identity.Mask&unix.STATX_MNT_ID_UNIQUE != 0 {
		store.DeviceNumber = fmt.Sprintf("%d:%d", unix.Major(mount.Dev), unix.Minor(mount.Dev))
		store.MountID = identity.Mnt_id
	}
	return store
}
