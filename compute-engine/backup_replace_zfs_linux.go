//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/storage-engine"
)

func stageBackupReplacementVolume(ctx context.Context, vm, current Definition, request, stage string,
	build func(string) (DiskConversion, error),
) (Definition, error) {
	return stageVMState(stage, func() (_ Definition, err error) {
		disk, err := build(stage)
		if err != nil {
			return Definition{}, err
		}
		vm.DiskGiB = disk.VirtualBytes >> 30
		if vm.DiskGiB<<30 != disk.VirtualBytes || !ValidDiskGiB(vm.DiskGiB) {
			return Definition{}, errRestoreVolumeSize
		}
		var constraints *storage.VMStorageConstraints
		vm.StoragePolicy = current.StoragePolicy
		if vm.StoragePolicy.Valid() {
			constraints = &vm.StoragePolicy.Constraints
		}
		volume, err := storage.PrepareVMReplacementVolume(ctx, vm.ID, current.ZFSVolume, disk.VirtualBytes, request, constraints)
		if err != nil {
			return Definition{}, err
		}
		vm.ZFSVolume = volume.Ref
		if vm.Version == Version {
			vm.Version = ZFSVolumeVersion
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, discardPreparedReplacementVolume(ctx, vm, request))
			}
		}()
		if err := vm.Validate(); err != nil {
			return Definition{}, err
		}
		path := filepath.Join(stage, "disk.qcow2")
		if err := verifyPreparedReplacementVolume(ctx, vm, request, path); err != nil {
			return Definition{}, err
		}
		if err := os.Remove(path); err != nil {
			return Definition{}, err
		}
		if err := writePrivateJobRecord(stage, restoreVolumeReceipt, vm); err != nil {
			return Definition{}, err
		}
		return vm, SyncDefinitions(stage)
	})
}

func verifyPreparedReplacementVolume(ctx context.Context, vm Definition, request, source string) error {
	disk, err := storage.OpenVMReplacementVolume(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes(), request)
	if err != nil {
		return err
	}
	defer disk.Close()
	return populateVerifiedRestoreVolume(ctx, disk, vm.SystemDiskBytes(), source)
}

func discardPreparedReplacementVolume(ctx context.Context, vm Definition, request string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	return storage.DiscardVMReplacementVolume(cleanup, vm.ID, vm.ZFSVolume, request)
}
