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
	root, err := storage.open()
	if err != nil {
		return DiskRestoreStorage{}, errors.Join(ErrLocalBackupStorage, err)
	}
	defer root.Close()
	if storage.mountID == "" || backupDirectoryMountID(root) != storage.mountID {
		return DiskRestoreStorage{}, ErrLocalBackupStorage
	}
	directory, err := openLocalRepositoryDirectory(root, DiskRestoreDirectory, create)
	if err != nil {
		return DiskRestoreStorage{}, errors.Join(ErrLocalBackupStorage, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(directory.Fd()), &stat); err != nil || stat.Uid != 0 || stat.Mode&0777 != 0700 {
		directory.Close()
		return DiskRestoreStorage{}, errors.Join(ErrLocalBackupStorage, err)
	}
	return DiskRestoreStorage{Dir: directory, Name: storage.Name, Path: filepath.Join(storage.path, DiskRestoreDirectory)}, nil
}
