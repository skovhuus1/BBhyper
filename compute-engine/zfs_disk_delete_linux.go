//go:build linux

package compute

import (
	"context"
	"errors"

	"virtualization-platform/storage-engine"
)

func CheckZFSSystemDiskDeletion(ctx context.Context, d Definition) error {
	file, err := storage.OpenVMVolumeForRead(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes())
	if err != nil {
		return err
	}
	defer file.Close()
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return ErrPowerState
		}
		return err
	}
	return storage.CheckVMVolumeDeletion(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes())
}
