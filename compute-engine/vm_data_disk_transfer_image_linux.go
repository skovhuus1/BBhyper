//go:build linux

package compute

import (
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

type managedDataDiskDirectory struct {
	directory, store *os.File
	name             string
}

func (location managedDataDiskDirectory) close() {
	if location.directory != nil {
		location.directory.Close()
	}
	if location.store != nil {
		location.store.Close()
	}
}

func (location managedDataDiskDirectory) removeEmptyMountedDirectory() error {
	if location.store == nil || location.directory == nil {
		return nil
	}
	var opened, current unix.Stat_t
	if err := unix.Fstat(int(location.directory.Fd()), &opened); err != nil {
		return err
	}
	if err := unix.Fstatat(int(location.store.Fd()), location.name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return location.store.Sync()
		}
		return err
	}
	if current.Dev != opened.Dev || current.Ino != opened.Ino {
		return ErrVMDataDiskConflict
	}
	err := unix.Unlinkat(int(location.store.Fd()), location.name, unix.AT_REMOVEDIR)
	if errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return location.store.Sync()
}

func openDataDiskTransferDirectories(ctx context.Context, stateRoot string, record dataDiskTransferRecord,
	resuming bool,
) (managedDataDiskDirectory, managedDataDiskDirectory, error) {
	source, err := openManagedDataDiskDirectory(ctx, stateRoot, record.Spec.SourceVMID, record.Source, false)
	if err != nil && (!resuming || !errors.Is(err, os.ErrNotExist)) {
		return source, managedDataDiskDirectory{}, err
	}
	target, err := openManagedDataDiskDirectory(ctx, stateRoot, record.Spec.TargetVMID, record.Target, true)
	if err != nil {
		source.close()
	}
	return source, target, err
}

func openManagedDataDiskDirectory(ctx context.Context, stateRoot, vmID string, disk VMDataDisk,
	destination bool,
) (_ managedDataDiskDirectory, err error) {
	if disk.StorageID == "" {
		path, err := vmDataDiskStateDirectory(stateRoot, vmID, destination)
		if err != nil {
			return managedDataDiskDirectory{}, err
		}
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return managedDataDiskDirectory{}, err
		}
		return managedDataDiskDirectory{directory: os.NewFile(uintptr(fd), path)}, nil
	}
	store, err := backup.OpenVMDataStore(ctx, disk.StorageID, false)
	if err != nil {
		return managedDataDiskDirectory{}, err
	}
	result := managedDataDiskDirectory{store: store, name: disk.mountedLocation().directory(vmID)}
	defer func() {
		if err != nil {
			result.close()
		}
	}()
	if destination {
		err := unix.Mkdirat(int(store.Fd()), result.name, 0700)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return managedDataDiskDirectory{}, err
		}
	}
	result.directory, err = openMountedDataDirectory(store, result.name)
	if err != nil {
		return managedDataDiskDirectory{}, err
	}
	if err := verifyDataDiskTransferDirectory(result, disk.StorageGeneration, destination); err != nil {
		return managedDataDiskDirectory{}, err
	}
	return result, nil
}

func verifyDataDiskTransferDirectory(location managedDataDiskDirectory, generation string, destination bool) error {
	if err := checkMountedDataRequest(location.directory, generation); err != nil {
		if !destination || !errors.Is(err, unix.ENODATA) {
			return err
		}
		entries, err := location.directory.ReadDir(1)
		if !errors.Is(err, io.EOF) || len(entries) != 0 {
			return errors.Join(ErrVMDataDiskTransferConflict, err)
		}
		if err := unix.Fsetxattr(int(location.directory.Fd()), mountedDataRestoreAttribute, []byte(generation), unix.XATTR_CREATE); err != nil {
			return err
		}
	}
	if destination {
		return errors.Join(location.directory.Sync(), location.store.Sync())
	}
	return nil
}

func (location managedDataDiskDirectory) openDisk(vmID string, disk VMDataDisk, access int) (*os.File, error) {
	if location.directory == nil {
		return nil, os.ErrNotExist
	}
	return (localMoveDisk{Store: disk.StorageID, Data: disk}).open(location.directory, Definition{ID: vmID}, access)
}

func verifyDataDiskTransferSource(record dataDiskTransferRecord, from, to managedDataDiskDirectory) (moveDiskStamp, error) {
	for _, directory := range []*os.File{from.directory, to.directory} {
		var filesystem unix.Statfs_t
		if err := unix.Fstatfs(int(directory.Fd()), &filesystem); err != nil {
			return moveDiskStamp{}, err
		}
		if filesystem.Flags&unix.ST_RDONLY != 0 {
			return moveDiskStamp{}, ErrVMDataDiskTransferMount
		}
	}
	var sourceMount, targetMount unix.Statx_t
	if err := unix.Statx(int(from.directory.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &sourceMount); err != nil {
		return moveDiskStamp{}, err
	}
	if err := unix.Statx(int(to.directory.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &targetMount); err != nil {
		return moveDiskStamp{}, err
	}
	if sourceMount.Mask&unix.STATX_MNT_ID == 0 || targetMount.Mask&unix.STATX_MNT_ID == 0 || sourceMount.Mnt_id != targetMount.Mnt_id {
		return moveDiskStamp{}, ErrVMDataDiskTransferMount
	}
	var existing unix.Stat_t
	err := unix.Fstatat(int(to.directory.Fd()), record.Target.fileName(), &existing, unix.AT_SYMLINK_NOFOLLOW)
	if !errors.Is(err, os.ErrNotExist) {
		return moveDiskStamp{}, errors.Join(ErrVMDataDiskTransferConflict, err)
	}
	image, err := from.openDisk(record.Spec.SourceVMID, record.Source, os.O_RDONLY)
	if err != nil {
		return moveDiskStamp{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	defer image.Close()
	return stampMoveDisk(image)
}

func moveDataDiskTransferImage(record dataDiskTransferRecord, from, to managedDataDiskDirectory) error {
	source, err := from.openDisk(record.Spec.SourceVMID, record.Source, os.O_RDONLY)
	if err == nil {
		defer source.Close()
		stamp, err := stampMoveDisk(source)
		if err != nil || stamp != record.Stamp {
			return errors.Join(ErrVMDataDiskTransferConflict, err)
		}
		if err := unix.Renameat2(int(from.directory.Fd()), record.Source.fileName(),
			int(to.directory.Fd()), record.Target.fileName(), unix.RENAME_NOREPLACE); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	target, err := to.openDisk(record.Spec.TargetVMID, record.Target, os.O_RDWR)
	if err != nil {
		return err
	}
	defer target.Close()
	stamp, err := stampMoveDisk(target)
	if err != nil || stamp != record.Stamp {
		return errors.Join(ErrVMDataDiskTransferConflict, err)
	}
	if record.Target.StorageID == "" {
		var owner unix.Stat_t
		if err := unix.Fstat(int(to.directory.Fd()), &owner); err != nil {
			return err
		}
		if err := target.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	if err := target.Sync(); err != nil {
		return err
	}
	if from.directory != nil {
		if err := from.directory.Sync(); err != nil {
			return err
		}
	}
	return to.directory.Sync()
}
