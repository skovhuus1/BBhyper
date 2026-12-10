package compute

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/backup-engine"
)

func VMBackupTrackingWriteMount(ctx context.Context, vmID, diskID string) (string, error) {
	vm, err := Load(DefinitionsDir, vmID)
	if err != nil {
		return "", err
	}
	storageID := vm.SystemDiskStorageID
	if diskID != "" {
		disk, err := backupTrackingDataDisk(vm, diskID)
		if err != nil {
			return "", err
		}
		storageID = disk.StorageID
	}
	if storageID == "" {
		return "", nil
	}
	return backup.VMStoreWriteMount(ctx, storageID)
}

func backupTrackingDataDisk(vm Definition, id string) (VMDataDisk, error) {
	for _, disk := range vm.DataDisks {
		if disk.ID == id {
			return disk, nil
		}
	}
	return VMDataDisk{}, ErrBackupTrackingChanged
}

func ResetBackupTracking(ctx context.Context, vmID string, request BackupTrackingReset) (BackupTrackingReport, error) {
	return resetBackupTracking(ctx, vmID, DefinitionsDir, "/var/lib", request)
}

func resetBackupTracking(ctx context.Context, vmID, definitions, state string, request BackupTrackingReset) (BackupTrackingReport, error) {
	if !request.Valid(vmID) {
		return BackupTrackingReport{}, ErrBackupTrackingChanged
	}
	var report BackupTrackingReport
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		retired, err := DefinitionRetired(definitions, vmID)
		if err != nil {
			return err
		}
		if retired {
			return ErrVMRetired
		}
		vm, err := Load(definitions, vmID)
		if err != nil {
			return err
		}
		if vm.ZFSVolume.Valid() || !backupCBTAvailable() {
			return ErrBackupTrackingUnsupported
		}
		if err := EnsureVMStorageMoveIdle(definitions, vmID); err != nil {
			return err
		}
		report = backupTrackingReport(vm, BackupTrackingUnconfigured)
		power, err := PowerState(ctx, vmID)
		if err != nil {
			return err
		}
		if request.DiskID != "" {
			report, err = resetDataDiskBackupTracking(ctx, vm, state, power, request)
			return err
		}
		switch power {
		case "running", "paused":
			return resetRuntimeBackupBitmaps(ctx, vm, request.Revision)
		case "stopped":
			return resetStoredBackupBitmaps(ctx, vm, state, request.Revision)
		default:
			return ErrPowerState
		}
	})
	return report, err
}

func resetRuntimeBackupBitmaps(ctx context.Context, vm Definition, revision string) error {
	return withMonitor(ctx, SocketPath(vm.ID), func(m *qmp) error {
		disk, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		if disk.Name == "" || disk.Image.Format != "qcow2" || disk.Image.Backing != nil {
			return ErrBackupTrackingUnsupported
		}
		bitmaps := inspectRuntimeBackupBitmaps(disk)
		return removeRuntimeBackupBitmaps(m, disk, bitmaps, vm.Revision(), revision, func() (blockMedium, error) {
			return qmpSystemDisk(m)
		})
	})
}

func removeRuntimeBackupBitmaps(m *qmp, disk blockMedium, bitmaps backupBitmapInventory, source, revision string, inspect func() (blockMedium, error)) error {
	if len(bitmaps.names) == 0 {
		return nil
	}
	if bitmaps.revision(source) != revision {
		return ErrBackupTrackingChanged
	}
	if err := m.removeDiskBitmaps(disk.Name, bitmaps.names); err != nil {
		return err
	}
	current, err := inspect()
	if err != nil {
		return err
	}
	if current.Name != disk.Name || current.File != disk.File || len(inspectRuntimeBackupBitmaps(current).names) != 0 {
		return errors.New("QEMU did not confirm the runtime backup tracking reset")
	}
	return nil
}

func resetStoredBackupBitmaps(ctx context.Context, vm Definition, state, revision string) error {
	layout, err := InspectVMState(state, vm.ID)
	if err != nil {
		return err
	}
	disk, err := openSystemDiskForBackupTracking(ctx, vm, layout)
	if errors.Is(err, ErrExportSource) {
		return ErrBackupTrackingUnsupported
	}
	if err != nil {
		return err
	}
	defer disk.file.Close()
	image, err := inspectBackupQCOW2(ctx, disk)
	if err != nil {
		return err
	}
	return removeStoredBackupBitmaps(ctx, disk, inspectStoredBackupBitmaps(image), vm.Revision(), revision)
}

func removeStoredBackupBitmaps(ctx context.Context, disk openDiskImport, bitmaps backupBitmapInventory, source, revision string) error {
	if len(bitmaps.names) == 0 {
		return nil
	}
	if bitmaps.revision(source) != revision {
		return ErrBackupTrackingChanged
	}
	if err := removeStoredDiskBitmaps(ctx, disk, bitmaps.names); err != nil {
		return err
	}
	current, err := inspectBackupQCOW2(ctx, disk)
	if err != nil {
		return err
	}
	if len(inspectStoredBackupBitmaps(current).names) != 0 {
		return errors.New("QEMU did not confirm the stored backup tracking reset")
	}
	return nil
}

func removeStoredDiskBitmaps(ctx context.Context, disk openDiskImport, names []string) error {
	sandbox := diskToolSandbox{credential: diskOwnerCredential(disk)}
	for _, name := range names {
		if _, err := sandbox.image(ctx, []*os.File{disk.file}, "bitmap", "--remove", "-f", "qcow2", importSource, name); err != nil {
			return err
		}
	}
	return nil
}

func resetDataDiskBackupTracking(ctx context.Context, vm Definition, state, power string, request BackupTrackingReset) (BackupTrackingReport, error) {
	disk, err := backupTrackingDataDisk(vm, request.DiskID)
	if err != nil {
		return BackupTrackingReport{}, err
	}
	layout, err := InspectVMState(state, vm.ID)
	if err != nil {
		return BackupTrackingReport{}, err
	}
	source, err := openDataDiskForBackupTracking(ctx, vm.ID, disk, layout)
	if err != nil {
		// The VM still exists. Its selected file or storage has changed.
		return BackupTrackingReport{}, errors.Join(ErrBackupTrackingChanged, err)
	}
	defer source.file.Close()
	signature := dataBackupTrackingSource(vm, disk, backupDiskIdentity(source))
	var report BackupTrackingReport
	reset := func(m *qmp) error {
		if m != nil && !disk.Disconnected {
			inspect := func() (blockMedium, error) {
				return runtimeDataDiskForBackupTracking(m, disk, source)
			}
			block, err := inspect()
			if err != nil {
				return err
			}
			if err := removeRuntimeBackupBitmaps(m, block, inspectRuntimeBackupBitmaps(block), signature, request.Revision, inspect); err != nil {
				return err
			}
		} else {
			image, err := inspectStoredDataDiskForBackupTracking(ctx, m, disk, source)
			if err != nil {
				return err
			}
			if err := removeStoredBackupBitmaps(ctx, source, inspectStoredBackupBitmaps(image), signature, request.Revision); err != nil {
				return err
			}
		}
		report = inspectVMBackupTracking(ctx, vm, layout, m)
		// Removal already re-checked the pinned file or QMP node. Keep that
		// confirmation even if a subsequent status poll could not re-open it.
		for i := range report.DataDisks {
			if report.DataDisks[i].DiskID == disk.ID {
				report.DataDisks[i] = DataDiskBackupTracking{DiskID: disk.ID, State: BackupTrackingUnconfigured}
				break
			}
		}
		return nil
	}
	switch power {
	case "running", "paused":
		err = withMonitor(ctx, SocketPath(vm.ID), reset)
	case "stopped":
		err = reset(nil)
	default:
		err = ErrPowerState
	}
	return report, err
}
