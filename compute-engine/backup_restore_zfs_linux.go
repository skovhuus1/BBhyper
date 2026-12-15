package compute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const restoreVolumeReceipt = ".bbhyper-zfs-restore.json"

var errRestoreVolumeSize = errors.New("an OpenZFS restore requires a system disk sized in whole GiB")

func VMRestoreZFSReady() bool {
	return VMRestoreReady() && ZFSSystemDiskReady()
}

func stageRestoredVMVolume(ctx context.Context, point *backup.Point, vm Definition, request, stage, pool string, direct bool) (_ Definition, err error) {
	size := point.Manifest.VirtualBytes
	vm.DiskGiB = size >> 30
	if size != vm.DiskGiB<<30 || !ValidDiskGiB(vm.DiskGiB) {
		return Definition{}, errRestoreVolumeSize
	}
	volume, err := storage.CreateVMRestoreVolume(ctx, vm.ID, pool, size, request)
	if err != nil {
		return Definition{}, err
	}
	vm.ZFSVolume = volume.Ref
	if vm.Version == Version {
		vm.Version = ZFSVolumeVersion
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, discardRestoreVolume(ctx, vm))
		}
	}()
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	if err := writeRestoreSystemVolume(ctx, point, volume, vm.ID, stage, direct); err != nil {
		return Definition{}, err
	}
	if err := writePrivateJobRecord(stage, restoreVolumeReceipt, vm); err != nil {
		return Definition{}, err
	}
	return vm, SyncDefinitions(stage)
}

func writeRestoreSystemVolume(ctx context.Context, point *backup.Point, volume storage.VMVolume, vmID, stage string, direct bool) error {
	disk, err := storage.OpenVMVolumeDevice(ctx, vmID, volume.Ref, volume.SizeBytes)
	if err != nil {
		return err
	}
	defer disk.Close()
	if direct {
		if err := lockZFSSystemDisk(ctx, disk); err != nil {
			return err
		}
		if err := point.RestoreChunkedDisk(ctx, disk); err != nil {
			return err
		}
		return storage.CheckVMVolumeDevice(disk, volume.SizeBytes)
	}
	path := filepath.Join(stage, backup.DiskName)
	if err := populateVerifiedRestoreVolume(ctx, disk, volume.SizeBytes, path); err != nil {
		return err
	}
	return os.Remove(path)
}

func populateVerifiedRestoreVolume(ctx context.Context, disk *os.File, size uint64, path string) error {
	source, _, err := openImportDisk(path)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := lockZFSSystemDisk(ctx, disk); err != nil {
		return err
	}
	files := []*os.File{source, disk}
	// Rewrite zero regions too, since an interrupted restore can leave old blocks.
	if _, err := runDiskImport(ctx, files, "convert", "-n", "-S", "0", "-f", "qcow2", "-O", "raw", importSource, importTarget); err != nil {
		return err
	}
	if err := disk.Sync(); err != nil {
		return err
	}
	if _, err := runDiskImport(ctx, files, "compare", "-f", "qcow2", "-F", "raw", importSource, importTarget); err != nil {
		return err
	}
	return storage.CheckVMVolumeDevice(disk, size)
}

func readVMProvisionReceipt(ctx context.Context, directory, id, request, pool string) (Definition, error) {
	if pool == "" {
		vm, err := readImportReceiptMetadata(directory, id, request)
		if err != nil {
			return Definition{}, err
		}
		for _, data := range vm.DataDisks {
			if data.ID == "" || data.StorageID != "" {
				continue
			}
			f, err := openVMDataDiskWithAccess(directory, data, os.O_RDONLY)
			if err != nil {
				return Definition{}, err
			}
			f.Close()
		}
		if vm.SystemDiskStorageID == "" {
			err = requireImportedDisk(filepath.Join(directory, "disk.qcow2"))
		} else {
			err = VerifyMountedSystemDisk(ctx, vm)
		}
		return vm, err
	}
	vm, err := readRestoreVolumeDefinition(directory, id, pool)
	if err != nil {
		return Definition{}, err
	}
	volume, err := storage.ReadVMVolume(ctx, id, vm.ZFSVolume)
	if err != nil {
		return Definition{}, err
	}
	if volume.RestoreIdentity != request || volume.ReadOnly || volume.SizeBytes != vm.SystemDiskBytes() {
		return Definition{}, ErrImportConflict
	}
	return vm, nil
}

func readRestoreVolumeDefinition(directory, id, pool string) (Definition, error) {
	if err := requirePrivateVMStateRoot(directory); err != nil {
		return Definition{}, err
	}
	file, info, err := openImportDisk(filepath.Join(directory, restoreVolumeReceipt))
	if err != nil {
		return Definition{}, err
	}
	defer file.Close()
	var vm Definition
	decoder := json.NewDecoder(io.LimitReader(file, maxDefinitionBytes+1))
	if info.Size > maxDefinitionBytes || info.Mode&0077 != 0 || decoder.Decode(&vm) != nil ||
		decoder.Decode(new(any)) != io.EOF || vm.Validate() != nil || vm.ID != id || vm.ZFSVolume.PoolGUID != pool {
		return Definition{}, ErrImportConflict
	}
	return vm, nil
}

func discardRestoreVolume(ctx context.Context, vm Definition) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	return storage.DestroyVMVolume(cleanup, vm.ID, vm.ZFSVolume)
}
