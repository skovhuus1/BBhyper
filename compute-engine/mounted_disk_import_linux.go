package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func stageMountedImport(ctx context.Context, vm Definition, request, stage string, convert func(string) (DiskConversion, error)) (Definition, error) {
	if !ValidMediaDigest(request) || !ValidID(vm.ID) || !ValidID(vm.SystemDiskStorageID) {
		return Definition{}, ErrImportConflict
	}
	store, err := backup.OpenVMSystemStore(ctx, vm.SystemDiskStorageID, true)
	if err != nil {
		return Definition{}, errors.Join(ErrMountedSystemDisk, err)
	}
	defer store.Close()

	name := mountedSystemDiskName(vm.ID)
	if existing, err := readPublishedMountedImport(store, name, request, vm); err == nil {
		return recordImportedDisk(vm, request, stage, existing)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Definition{}, err
	}

	// Keep conversion staging on the selected filesystem. Only this import
	// can use its private filename and the caller holds the import lock.
	temp := ".import-" + vm.ID + "-" + request + ".qcow2"
	fd := int(store.Fd())
	if err := removeMountedImportStage(fd, temp); err != nil {
		return Definition{}, err
	}
	defer removeMountedImportStage(fd, temp)
	disk, err := convert(filepath.Join(fmt.Sprintf("/proc/self/fd/%d", fd), temp))
	if err != nil {
		return Definition{}, err
	}
	target, err := openMountedImportFile(fd, temp, unix.O_RDWR)
	if err != nil {
		return Definition{}, err
	}
	defer target.Close()

	staged := withImportedDisk(vm, request, disk)
	if err := staged.Validate(); err != nil {
		return Definition{}, err
	}
	if err := stampMountedSystemDisk(target, staged); err != nil {
		return Definition{}, err
	}
	if err := verifyMountedSystemDiskFile(target, staged); err != nil {
		return Definition{}, err
	}
	if err := target.Sync(); err != nil {
		return Definition{}, err
	}
	recorded, err := recordImportedDisk(vm, request, stage, disk)
	if err != nil {
		return Definition{}, err
	}
	if err := ctx.Err(); err != nil {
		return Definition{}, err
	}
	if err := unix.Renameat2(fd, temp, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return Definition{}, err
	}
	return recorded, store.Sync()
}

func readPublishedMountedImport(store *os.File, name, request string, vm Definition) (DiskConversion, error) {
	disk, err := openMountedImportFile(int(store.Fd()), name, unix.O_RDONLY)
	if err != nil {
		return DiskConversion{}, err
	}
	defer disk.Close()
	saved, err := readMountedImport(disk)
	if err != nil || saved.Request != request {
		return DiskConversion{}, errors.Join(ErrImportConflict, err)
	}
	vm.ImportedDisk = saved
	vm.DiskGiB = saved.sizeGiB()
	if err := verifyMountedSystemDiskFile(disk, vm); err != nil {
		return DiskConversion{}, err
	}
	if err := store.Sync(); err != nil {
		return DiskConversion{}, err
	}
	return DiskConversion{Format: "qcow2", SourceFormat: saved.SourceFormat,
		VirtualBytes: saved.VirtualBytes, PackageFormat: saved.PackageFormat}, nil
}

func openMountedImportFile(dir int, name string, access int) (*os.File, error) {
	fd, err := unix.Openat2(dir, name, &unix.OpenHow{
		Flags:   uint64(access | unix.O_NONBLOCK | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != 0 || stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		file.Close()
		return nil, errors.Join(ErrImportConflict, err)
	}
	return file, nil
}

func removeMountedImportStage(dir int, name string) error {
	file, err := openMountedImportFile(dir, name, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	return unix.Unlinkat(dir, name, 0)
}
