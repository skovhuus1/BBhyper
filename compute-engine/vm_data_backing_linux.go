package compute

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

func ObserveVMDataDiskStorage(ctx context.Context, id string, layout ManagedVMState, disk VMDataDisk) VMDiskObservation {
	var file *os.File
	var err error
	if disk.StorageID != "" {
		file, err = openMountedVMDataDisk(ctx, id, disk, unix.O_RDONLY)
	} else if layout.Directory {
		file, err = openVMDataDiskWithAccess(layout.directoryPath, disk, unix.O_RDONLY)
	}
	if err != nil || file == nil {
		return VMDiskObservation{}
	}
	defer file.Close()
	return observeManagedQCOW2(file)
}

func observeLocalSystemDisk(root *os.Root, path string) VMDiskObservation {
	file, err := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return VMDiskObservation{}
	}
	defer file.Close()
	return observeManagedQCOW2(file)
}

func observeManagedQCOW2(file *os.File) VMDiskObservation {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return VMDiskObservation{}
	}
	observation := VMDiskObservation{
		Backing: storage.FileBlockBacking(info), AllocatedBytes: allocatedDiskBytes(info),
	}
	if count, _, _, err := readQCOW2SnapshotIndex(file, info.Size(), 0); err == nil {
		observation.SnapshotDependencies = &storage.DiskSnapshotDependencies{Snapshots: count}
	}
	return observation
}
