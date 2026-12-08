package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const mountedDataRestoreAttribute = "user.bbhyper.restore-request"

func mountedVMDataReady() bool {
	if !ZFSSystemDiskReady() {
		return false
	}
	unit, err := os.ReadFile("/etc/systemd/system/bbhyper-vm-disk@.service")
	return err == nil && strings.Contains(string(unit), "\nReadWritePaths=-/mnt/bbhyper-backup-volumes\n")
}

func openMountedDataDirectory(store *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat2(int(store.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != 0 || stat.Mode&0777 != 0700 {
		unix.Close(fd)
		return nil, errors.Join(ErrVMDataDiskConflict, err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func openMountedDataFile(directory *os.File, disk VMDataDisk, access int) (*os.File, error) {
	fd, err := unix.Openat2(int(directory.Fd()), disk.fileName(), &unix.OpenHow{
		Flags:   uint64(access | unix.O_NONBLOCK | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), disk.fileName())
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != 0 || stat.Nlink != 1 {
		file.Close()
		return nil, errors.Join(ErrVMDataDiskConflict, err)
	}
	if err := checkVMDataDisk(file, disk); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func openMountedVMDataDisk(ctx context.Context, vmID string, disk VMDataDisk, access int) (*os.File, error) {
	if !ValidID(vmID) || !disk.Valid() || disk.StorageID == "" {
		return nil, ErrVMDataDiskConflict
	}
	store, err := backup.OpenVMDataStore(ctx, disk.StorageID, false)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	directory, err := openMountedDataDirectory(store, vmID)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	if _, err := mountedDataRequest(directory); err != nil {
		return nil, err
	}
	return openMountedDataFile(directory, disk, access)
}

func verifyMountedVMDataDisks(ctx context.Context, vm Definition) error {
	for _, disk := range vm.DataDisks {
		if disk.StorageID == "" {
			continue
		}
		file, err := openMountedVMDataDisk(ctx, vm.ID, disk, os.O_RDONLY)
		if err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return nil
}

type mountedDataRestore struct {
	id, staging, request string
	store, directory     *os.File
	existing             bool
}

func prepareMountedDataRestore(ctx context.Context, vm Definition, storeID, request string) (_ *mountedDataRestore, err error) {
	if !ValidID(vm.ID) || !ValidMediaDigest(request) || vm.DataDisks.mountedCount() == 0 {
		return nil, ErrVMDataDiskConflict
	}
	for _, disk := range vm.DataDisks {
		if disk != (VMDataDisk{}) && disk.StorageID != storeID {
			return nil, ErrVMDataDiskConflict
		}
	}
	store, err := backup.OpenVMDataStore(ctx, storeID, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			store.Close()
		}
	}()
	restore := &mountedDataRestore{id: vm.ID, staging: ".restore-" + vm.ID + "-" + request, request: request, store: store}
	directory, err := openMountedDataDirectory(store, vm.ID)
	if err == nil {
		recorded, err := mountedDataRequest(directory)
		if err != nil || recorded != request {
			directory.Close()
			return nil, errors.Join(ErrVMDataDiskConflict, err)
		}
		restore.directory, restore.existing = directory, true
		return restore, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := removeMountedDataDirectory(store, restore.staging, vm.DataDisks, false, ""); err != nil {
		return nil, err
	}
	if err := unix.Mkdirat(int(store.Fd()), restore.staging, 0700); err != nil {
		return nil, err
	}
	directory, err = openMountedDataDirectory(store, restore.staging)
	if err != nil {
		return nil, err
	}
	restore.directory = directory
	return restore, nil
}

func mountedDataRequest(directory *os.File) (string, error) {
	var stamp [64]byte
	size, err := unix.Fgetxattr(int(directory.Fd()), mountedDataRestoreAttribute, stamp[:])
	value := string(stamp[:])
	if err != nil || size != len(stamp) || !ValidMediaDigest(value) {
		return "", errors.Join(ErrVMDataDiskConflict, err)
	}
	return value, nil
}

func (restore *mountedDataRestore) stageDisk(ctx context.Context, source *os.File, entry backup.File, disk VMDataDisk) error {
	if restore.existing {
		file, err := openMountedDataFile(restore.directory, disk, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer file.Close()
		return backup.CheckFile(ctx, file, entry)
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", restore.directory.Fd()))
	if err != nil {
		return err
	}
	defer root.Close()
	if err := copyBackupFile(ctx, root, disk.fileName(), source, entry.Bytes); err != nil {
		return err
	}
	if err := verifyRestoredVMDataDisk(root, disk); err != nil {
		return err
	}
	file, err := openMountedDataFile(restore.directory, disk, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	return backup.CheckFile(ctx, file, entry)
}

func (restore *mountedDataRestore) publish(ctx context.Context, storeID string) error {
	current, err := backup.OpenVMDataStore(ctx, storeID, false)
	if err != nil {
		return err
	}
	defer current.Close()
	info, err := restore.store.Stat()
	if err != nil {
		return err
	}
	now, err := current.Stat()
	if err != nil || !os.SameFile(info, now) {
		return errors.Join(backup.ErrLocalBackupStorage, err)
	}
	if restore.existing {
		return restore.store.Sync()
	}
	if err := unix.Fsetxattr(int(restore.directory.Fd()), mountedDataRestoreAttribute, []byte(restore.request), unix.XATTR_CREATE); err != nil {
		return err
	}
	if err := restore.directory.Sync(); err != nil {
		return err
	}
	dir := int(restore.store.Fd())
	if err := unix.Renameat2(dir, restore.staging, dir, restore.id, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	restore.existing = true
	return restore.store.Sync()
}

func (restore *mountedDataRestore) close(disks VMDataDisks) error {
	restore.directory.Close()
	defer restore.store.Close()
	if restore.existing {
		return nil
	}
	return removeMountedDataDirectory(restore.store, restore.staging, disks, false, "")
}

func removeMountedDataDirectory(store *os.File, name string, disks VMDataDisks, verify bool, request string) error {
	directory, err := openMountedDataDirectory(store, name)
	if errors.Is(err, os.ErrNotExist) {
		return store.Sync()
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	if verify {
		recorded, err := mountedDataRequest(directory)
		if err != nil || request != "" && recorded != request {
			return errors.Join(ErrVMDataDiskConflict, err)
		}
	}
	fd := int(directory.Fd())
	for _, disk := range disks {
		if disk == (VMDataDisk{}) {
			continue
		}
		if verify {
			file, err := openMountedDataFile(directory, disk, os.O_RDONLY)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
		}
		if err := unix.Unlinkat(fd, disk.fileName(), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := directory.Sync(); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(store.Fd()), name, unix.AT_REMOVEDIR); err != nil {
		return err
	}
	return store.Sync()
}

func discardUnpublishedMountedData(ctx context.Context, vm Definition, request string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	return removeMountedVMDataDisks(cleanup, vm, request)
}

// RemoveMountedVMDataDisks is called after the approved deletion is persisted.
func RemoveMountedVMDataDisks(ctx context.Context, vm Definition) error {
	return removeMountedVMDataDisks(ctx, vm, "")
}

func removeMountedVMDataDisks(ctx context.Context, vm Definition, request string) error {
	if !ValidID(vm.ID) || !vm.DataDisks.Valid(vm.ID) {
		return ErrVMDataDiskConflict
	}
	stores := make(map[string]VMDataDisks)
	for i, disk := range vm.DataDisks {
		if disk.StorageID == "" {
			continue
		}
		disks := stores[disk.StorageID]
		disks[i] = disk
		stores[disk.StorageID] = disks
	}
	for id, disks := range stores {
		store, err := backup.OpenVMDataStore(ctx, id, false)
		if err != nil {
			return err
		}
		err = removeMountedDataDirectory(store, vm.ID, disks, true, request)
		store.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
