package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

type DiskRestoreStorage struct {
	Dir  *os.File
	Name string
	Path string
}

func OpenDiskRestoreStorage(ctx context.Context, id string, create bool) (DiskRestoreStorage, error) {
	storage, err := findLocalBackupStorage(ctx, id, false)
	if err != nil {
		return DiskRestoreStorage{}, errors.Join(ErrLocalBackupStorage, err)
	}
	return openDiskRestoreStorage(storage, create)
}

func openDiskRestoreStorage(storage localBackupStorage, create bool) (DiskRestoreStorage, error) {
	directory, err := openManagedStorageDirectory(storage, DiskRestoreDirectory, create)
	if err != nil {
		if !errors.Is(err, ErrLocalBackupStorage) {
			err = errors.Join(ErrLocalBackupStorage, err)
		}
		return DiskRestoreStorage{}, err
	}
	return DiskRestoreStorage{Dir: directory, Name: storage.Name, Path: filepath.Join(storage.path, DiskRestoreDirectory)}, nil
}

func VMDataStoreChoices(ctx context.Context) ([]LocalBackupStorage, error) {
	stores, err := localBackupStorageChoices(ctx)
	if err != nil {
		return nil, err
	}
	choices := make([]LocalBackupStorage, 0, len(stores))
	for _, store := range stores {
		if store.path != localBackupRoot {
			choices = append(choices, store.LocalBackupStorage)
		}
	}
	return choices, nil
}

// OpenVMDataStore pins the private VM disk directory on a mounted local datastore.
// OpenBackupScratch pins the selected mount and validates the private directory.
func OpenBackupScratch(ctx context.Context, id string) (*os.File, error) {
	return openVMStore(ctx, id, ".bbhyper-backup-scratch", true, false)
}

func OpenVMDataStore(ctx context.Context, id string, create bool) (*os.File, error) {
	return openVMStore(ctx, id, ".bbhyper-vm-data-disks", create, false)
}

func OpenVMSystemStore(ctx context.Context, id string, create bool) (*os.File, error) {
	return openVMStore(ctx, id, storage.LocalVMSystemDirectory, create, false)
}

func OpenVMDataStoreForInspection(ctx context.Context, id string) (*os.File, error) {
	return openVMStore(ctx, id, ".bbhyper-vm-data-disks", false, true)
}

func OpenVMSystemStoreForInspection(ctx context.Context, id string) (*os.File, error) {
	return openVMStore(ctx, id, storage.LocalVMSystemDirectory, false, true)
}

// VMStoreWriteMount returns the verified datastore mount for a worker's
// write allowlist. Binding a child file would break the disk opener's
// verification that the file is on the datastore's own mount.
func VMStoreWriteMount(ctx context.Context, id string) (string, error) {
	store, err := findLocalBackupStorage(ctx, id, false)
	if err != nil || store.path == localBackupRoot {
		return "", errors.Join(ErrLocalBackupStorage, err)
	}
	return store.path, nil
}

func openVMStore(ctx context.Context, id, directory string, create, inspectOnly bool) (*os.File, error) {
	storage, err := lookupLocalBackupStorage(ctx, id, false, inspectOnly)
	if err != nil || storage.path == localBackupRoot {
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	return openManagedStorageDirectory(storage, directory, create)
}

func openManagedStorageDirectory(storage localBackupStorage, name string, create bool) (*os.File, error) {
	root, err := storage.open()
	if err != nil {
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	defer root.Close()
	if storage.mountID == "" || backupDirectoryMountID(root) != storage.mountID {
		return nil, ErrLocalBackupStorage
	}
	directory, err := openLocalRepositoryDirectory(root, name, create)
	if err != nil {
		// Once the mount is pinned, an absent managed directory proves
		// there are no files here. Failure to open the mount does not.
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(directory.Fd()), &stat); err != nil || stat.Uid != 0 || stat.Mode&0777 != 0700 {
		directory.Close()
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	return directory, nil
}
