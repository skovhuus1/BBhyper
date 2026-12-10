//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

// openColdSystemDisk pins the disk while a stopped guest's state is copied.
// The volume lease also prevents a managed start from writing to a zvol during
// conversion. The caller holds the shared definition lock while checking power.
func openColdSystemDisk(ctx context.Context, vm Definition, layout ManagedVMState) (openDiskImport, error) {
	if vm.SystemDiskStorageID != "" {
		if layout.diskPath != "" {
			return openDiskImport{}, ErrVMStateLayout
		}
		file, err := openMountedSystemDisk(ctx, vm, os.O_RDONLY)
		if err != nil {
			return openDiskImport{}, err
		}
		var info unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &info); err != nil {
			file.Close()
			return openDiskImport{}, err
		}
		source := diskConverterInput(file, info)
		source.managedSnapshots = true
		return source, nil
	}
	if !vm.ZFSVolume.Valid() {
		if !layout.Disk {
			return openDiskImport{}, ErrExportSource
		}
		if err := validateImportedDisk(layout.directoryPath, vm); err != nil {
			return openDiskImport{}, err
		}
		file, info, err := openImportDisk(layout.diskPath)
		if err != nil {
			return openDiskImport{}, err
		}
		source := diskConverterInput(file, info)
		// Copy the active disk view and leave historic snapshots on the source.
		source.managedSnapshots = true
		return source, nil
	}
	if layout.Disk {
		return openDiskImport{}, ErrVMStateLayout
	}
	return openColdZFSSystemDisk(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes())
}

func openColdZFSSystemDisk(ctx context.Context, vmID string, ref storage.VMVolumeRef, size uint64) (openDiskImport, error) {
	file, err := storage.OpenVMVolumeForRead(ctx, vmID, ref, size)
	if errors.Is(err, storage.ErrVMVolumeNotFound) || errors.Is(err, storage.ErrVMVolumeChanged) {
		return openDiskImport{}, ErrExportSource
	}
	if err != nil {
		return openDiskImport{}, err
	}
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		file.Close()
		return openDiskImport{}, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		file.Close()
		return openDiskImport{}, err
	}
	return openDiskImport{
		file: file, info: info, format: "raw", driver: "raw",
		argument: importSource, extent: importSource, size: int64(size),
	}, nil
}

func verifyColdZFSSystemDisk(ctx context.Context, vm Definition, file *os.File) error {
	volume, err := storage.ReadVMVolume(ctx, vm.ID, vm.ZFSVolume)
	if err != nil {
		return err
	}
	if volume.SizeBytes != vm.SystemDiskBytes() {
		return storage.ErrVMVolumeChanged
	}
	return storage.CheckVMVolumeReadHandle(file, vm.SystemDiskBytes())
}
