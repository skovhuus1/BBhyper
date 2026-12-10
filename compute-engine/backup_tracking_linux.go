package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"virtualization-platform/backup-engine"
)

func VMBackupTrackingReady() bool { return backupCBTAvailable() }

func ReadBackupTracking(ctx context.Context, vm Definition) (BackupTrackingReport, error) {
	return readBackupTracking(ctx, vm, DefinitionsDir, "/var/lib")
}

func readBackupTracking(ctx context.Context, vm Definition, definitions, state string) (BackupTrackingReport, error) {
	var report BackupTrackingReport
	err := WithDefinitionLock(ctx, definitions, false, func() error {
		current, err := Load(definitions, vm.ID)
		if err != nil {
			return err
		}
		if current.Revision() != vm.Revision() || EnsureVMStorageMoveIdle(definitions, vm.ID) != nil {
			return ErrBackupTrackingChanged
		}
		report = backupTrackingReport(vm, BackupTrackingUnsupported)
		if vm.ZFSVolume.Valid() || !backupCBTAvailable() {
			for index := range report.DataDisks {
				report.DataDisks[index].State = BackupTrackingFullCopy
			}
			return nil
		}
		power, err := PowerState(ctx, vm.ID)
		if err != nil {
			return err
		}
		layout, err := InspectVMState(state, vm.ID)
		if err != nil {
			return err
		}
		switch power {
		case "running", "paused":
			return withMonitor(ctx, SocketPath(vm.ID), func(m *qmp) error {
				report = inspectVMBackupTracking(ctx, vm, layout, m)
				return ctx.Err()
			})
		case "stopped":
			report = inspectVMBackupTracking(ctx, vm, layout, nil)
			return ctx.Err()
		default:
			return ErrPowerState
		}
	})
	return report, err
}

func inspectVMBackupTracking(ctx context.Context, vm Definition, layout ManagedVMState, monitor *qmp) BackupTrackingReport {
	bitmaps, err := inspectSystemBackupTracking(ctx, vm, layout, monitor)
	var report BackupTrackingReport
	switch {
	case errors.Is(err, ErrBackupTrackingUnsupported), errors.Is(err, ErrExportSource):
		report = backupTrackingReport(vm, BackupTrackingUnsupported)
	case err != nil:
		report = backupTrackingReport(vm, BackupTrackingUnavailable)
	default:
		report = bitmaps.report(vm)
	}
	readDataDiskTracking(ctx, &report, vm, layout, monitor)
	return report
}

func inspectSystemBackupTracking(ctx context.Context, vm Definition, layout ManagedVMState, monitor *qmp) (backupBitmapInventory, error) {
	if monitor != nil {
		disk, err := qmpSystemDisk(monitor)
		if err == nil && (disk.Image.Format != "qcow2" || disk.Image.Backing != nil) {
			return backupBitmapInventory{}, ErrBackupTrackingUnsupported
		}
		return inspectRuntimeBackupBitmaps(disk), err
	}
	disk, err := openSystemDiskForBackupTracking(ctx, vm, layout)
	if err != nil {
		return backupBitmapInventory{}, err
	}
	defer disk.file.Close()
	image, err := inspectBackupQCOW2(ctx, disk)
	return inspectStoredBackupBitmaps(image), err
}

func openSystemDiskForBackupTracking(ctx context.Context, vm Definition, layout ManagedVMState) (openDiskImport, error) {
	if vm.SystemDiskStorageID == "" {
		return openColdSystemDisk(ctx, vm, layout)
	}
	if layout.diskPath != "" {
		return openDiskImport{}, ErrVMStateLayout
	}
	store, err := backup.OpenVMSystemStoreForInspection(ctx, vm.SystemDiskStorageID)
	if err != nil {
		return openDiskImport{}, err
	}
	defer store.Close()
	return backupTrackingDisk(openSystemDiskInStore(store, vm, os.O_RDONLY))
}

type backupBitmapInventory struct {
	names  []string
	active int
}

func (bitmaps *backupBitmapInventory) include(name string, usable bool) {
	if managedBackupBitmap(name) {
		bitmaps.names = append(bitmaps.names, name)
		if usable {
			bitmaps.active++
		}
	}
}

func inspectRuntimeBackupBitmaps(disk blockMedium) backupBitmapInventory {
	var bitmaps backupBitmapInventory
	for _, bitmap := range disk.Bitmaps {
		bitmaps.include(bitmap.Name, bitmap.Persistent && bitmap.Recording && !bitmap.Inconsistent && bitmap.Granularity == backupBitmapGranularity)
	}
	return bitmaps
}

func inspectStoredBackupBitmaps(image diskImage) backupBitmapInventory {
	var bitmaps backupBitmapInventory
	for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
		bitmaps.include(bitmap.Name, bitmap.usable())
	}
	return bitmaps
}

func (bitmaps backupBitmapInventory) report(vm Definition) BackupTrackingReport {
	report := backupTrackingReport(vm, backupTrackingState(bitmaps.active, len(bitmaps.names)-bitmaps.active))
	report.ResetRevision = bitmaps.revision(report.ConfigurationRevision)
	return report
}

func (bitmaps backupBitmapInventory) revision(source string) string {
	if len(bitmaps.names) == 0 {
		return ""
	}
	slices.Sort(bitmaps.names)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(source+"\x00"+strings.Join(bitmaps.names, "\x00"))))
}

func backupTrackingState(active, unusable int) string {
	switch {
	case active != 0 && unusable != 0:
		return BackupTrackingPartial
	case active != 0:
		return BackupTrackingActive
	case unusable != 0:
		return BackupTrackingNeedsFull
	default:
		return BackupTrackingUnconfigured
	}
}
