package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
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
func OpenVMDataStore(ctx context.Context, id string, create bool) (*os.File, error) {
	storage, err := findLocalBackupStorage(ctx, id, false)
	if err != nil || storage.path == localBackupRoot {
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	return openManagedStorageDirectory(storage, ".bbhyper-vm-data-disks", create)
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
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(directory.Fd()), &stat); err != nil || stat.Uid != 0 || stat.Mode&0777 != 0700 {
		directory.Close()
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	return directory, nil
}
