package compute

import (
	"context"
	"errors"
	"os"
)

func ResetBackupTracking(ctx context.Context, vmID string, request BackupTrackingReset) (BackupTrackingReport, error) {
	return resetBackupTracking(ctx, vmID, DefinitionsDir, "/var/lib", request)
}

func resetBackupTracking(ctx context.Context, vmID, definitions, state string, request BackupTrackingReset) (BackupTrackingReport, error) {
	if !request.Valid() || !ValidID(vmID) {
		return BackupTrackingReport{}, ErrBackupTrackingChanged
	}
	report := BackupTrackingReport{VMID: vmID, State: BackupTrackingUnconfigured}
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
		power, err := PowerState(ctx, vmID)
		if err != nil {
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
		if len(bitmaps.names) == 0 {
			return nil
		}
		if bitmaps.report(vm).ResetRevision != revision {
			return ErrBackupTrackingChanged
		}
		type bitmapRemoval struct {
			Type string `json:"type"`
			Data struct {
				Node string `json:"node"`
				Name string `json:"name"`
			} `json:"data"`
		}
		request := struct {
			Actions []bitmapRemoval `json:"actions"`
		}{Actions: make([]bitmapRemoval, 0, len(bitmaps.names))}
		for _, name := range bitmaps.names {
			action := bitmapRemoval{Type: "block-dirty-bitmap-remove"}
			action.Data.Node, action.Data.Name = disk.Name, name
			request.Actions = append(request.Actions, action)
		}
		if err := m.callWith("transaction", request, nil); err != nil {
			return err
		}
		current, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		if current.Name != disk.Name || current.File != disk.File || len(inspectRuntimeBackupBitmaps(current).names) != 0 {
			return errors.New("QEMU did not confirm the runtime backup tracking reset")
		}
		return nil
	})
}

func resetStoredBackupBitmaps(ctx context.Context, vm Definition, state, revision string) error {
	layout, err := InspectVMState(state, vm.ID)
	if err != nil {
		return err
	}
	disk, err := openColdSystemDisk(ctx, vm, layout)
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
	bitmaps := inspectStoredBackupBitmaps(image)
	if len(bitmaps.names) == 0 {
		return nil
	}
	if bitmaps.report(vm).ResetRevision != revision {
		return ErrBackupTrackingChanged
	}
	sandbox := diskToolSandbox{credential: diskOwnerCredential(disk)}
	for _, name := range bitmaps.names {
		if _, err := sandbox.image(ctx, []*os.File{disk.file}, "bitmap", "--remove", "-f", "qcow2", importSource, name); err != nil {
			return err
		}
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
