package compute

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func readDataDiskTracking(ctx context.Context, report *BackupTrackingReport, vm Definition, layout ManagedVMState, monitor *qmp) {
	index := 0
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		tracking := &report.DataDisks[index]
		bitmaps, identity, err := inspectDataDiskBackupTracking(ctx, vm.ID, disk, layout, monitor)
		switch {
		case errors.Is(err, ErrBackupTrackingUnsupported):
			tracking.State = BackupTrackingFullCopy
		case err == nil:
			tracking.State = backupTrackingState(bitmaps.active, len(bitmaps.names)-bitmaps.active)
			tracking.ResetRevision = bitmaps.revision(dataBackupTrackingSource(vm, disk, identity))
		}
		index++
	}
}

func dataBackupTrackingSource(vm Definition, disk VMDataDisk, identity string) string {
	return vm.Revision() + "\x00" + disk.ID + "\x00" + identity
}

func inspectDataDiskBackupTracking(ctx context.Context, vmID string, disk VMDataDisk, layout ManagedVMState, monitor *qmp) (backupBitmapInventory, string, error) {
	source, err := openDataDiskForBackupTracking(ctx, vmID, disk, layout)
	if err != nil {
		return backupBitmapInventory{}, "", err
	}
	defer source.file.Close()
	if monitor != nil && !disk.Disconnected {
		block, err := runtimeDataDiskForBackupTracking(monitor, disk, source)
		return inspectRuntimeBackupBitmaps(block), backupDiskIdentity(source), err
	}
	image, err := inspectStoredDataDiskForBackupTracking(ctx, monitor, disk, source)
	return inspectStoredBackupBitmaps(image), backupDiskIdentity(source), err
}

func runtimeDataDiskForBackupTracking(m *qmp, disk VMDataDisk, source openDiskImport) (blockMedium, error) {
	state, err := m.dataDiskLayout(disk)
	if err != nil {
		return blockMedium{}, err
	}
	if state.block == nil {
		return blockMedium{}, ErrVMDataDiskConflict
	}
	if err := verifyLiveDataDiskFile(m, source.file, state.fd); err != nil {
		return blockMedium{}, err
	}
	if len(state.block.Image.Snapshots) != 0 {
		return blockMedium{}, ErrBackupTrackingUnsupported
	}
	return *state.block, nil
}

func inspectStoredDataDiskForBackupTracking(ctx context.Context, monitor *qmp, disk VMDataDisk, source openDiskImport) (diskImage, error) {
	if monitor != nil {
		attached, err := monitor.attachedDataDisk(disk)
		if err != nil {
			return diskImage{}, err
		}
		if attached != nil {
			return diskImage{}, ErrVMDataDiskConflict
		}
	}
	image, err := inspectBackupQCOW2(ctx, source)
	if err == nil && len(image.Snapshots) != 0 {
		return diskImage{}, ErrBackupTrackingUnsupported
	}
	return image, err
}

func openDataDiskForBackupTracking(ctx context.Context, vmID string, disk VMDataDisk, layout ManagedVMState) (openDiskImport, error) {
	if disk.StorageID != "" {
		store, err := backup.OpenVMDataStoreForInspection(ctx, disk.StorageID)
		if err != nil {
			return openDiskImport{}, err
		}
		defer store.Close()
		return backupTrackingDisk(openVMDataDiskInStore(store, vmID, disk, os.O_RDONLY))
	}
	if !layout.Directory {
		return openDiskImport{}, ErrVMDataDiskUnavailable
	}
	return backupTrackingDisk(openVMDataDiskWithAccess(layout.directoryPath, disk, os.O_RDONLY))
}

func backupTrackingDisk(file *os.File, err error) (openDiskImport, error) {
	if err != nil {
		return openDiskImport{}, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		file.Close()
		return openDiskImport{}, err
	}
	return diskConverterInput(file, info), nil
}
