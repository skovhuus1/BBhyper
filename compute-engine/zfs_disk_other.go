//go:build !linux

package compute

import (
	"context"
	"os"

	"virtualization-platform/storage-engine"
)

func ServeZFSSystemDisk(context.Context) error { return storage.ErrZFSUnavailable }

func ZFSSystemDiskReady() bool { return false }

func CheckZFSSystemDiskDeletion(context.Context, Definition) error { return storage.ErrZFSUnavailable }

func growStoppedZFSSystemDisk(context.Context, Definition, uint64) error {
	return storage.ErrZFSUnavailable
}

func openVMDisks(ctx context.Context, d Definition) (*os.File, []*os.File, error) {
	if d.DataDisks.bootMountedCount() != 0 {
		return nil, nil, ErrVMDataDiskUnsupported
	}
	device, err := openSingleSystemDisk(ctx, d)
	return device, nil, err
}

func openSingleSystemDisk(_ context.Context, d Definition) (*os.File, error) {
	if d.ZFSVolume.Valid() {
		return nil, storage.ErrZFSUnavailable
	}
	if d.SystemDiskStorageID != "" {
		return nil, ErrMountedSystemDisk
	}
	return nil, nil
}
