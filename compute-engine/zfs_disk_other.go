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

func openZFSSystemDisk(_ context.Context, d Definition, _ *LiveMigrationVMRequest) (*os.File, error) {
	if d.ZFSVolume.Valid() {
		return nil, storage.ErrZFSUnavailable
	}
	return nil, nil
}
