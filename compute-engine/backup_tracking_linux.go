package compute

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
)

func VMBackupTrackingReady() bool { return backupCBTAvailable() }

func ReadBackupTracking(ctx context.Context, vm Definition) (BackupTrackingReport, error) {
	return readBackupTracking(ctx, vm, DefinitionsDir, "/var/lib")
}

func readBackupTracking(ctx context.Context, vm Definition, definitions, state string) (BackupTrackingReport, error) {
	report := BackupTrackingReport{VMID: vm.ID, State: BackupTrackingUnsupported}
	if vm.ZFSVolume.Valid() || !backupCBTAvailable() {
		return report, nil
	}
	err := WithDefinitionLock(ctx, definitions, false, func() error {
		power, err := PowerState(ctx, vm.ID)
		if err != nil {
			return err
		}
		var active, unusable int
		switch power {
		case "running", "paused":
			err := withMonitor(ctx, SocketPath(vm.ID), func(m *qmp) error {
				disk, err := qmpSystemDisk(m)
				if err != nil {
					return err
				}
				if disk.Image.Format != "qcow2" || disk.Image.Backing != nil {
					return nil
				}
				for _, bitmap := range disk.Bitmaps {
					if !managedBackupBitmap(bitmap.Name) {
						continue
					}
					if bitmap.Persistent && bitmap.Recording && !bitmap.Inconsistent && bitmap.Granularity == backupBitmapGranularity {
						active++
					} else {
						unusable++
					}
				}
				report.State = backupTrackingState(active, unusable)
				return nil
			})
			return err
		case "stopped":
			layout, err := InspectVMState(state, vm.ID)
			if err != nil {
				return err
			}
			disk, err := openColdSystemDisk(ctx, vm, layout)
			if errors.Is(err, ErrExportSource) {
				return nil
			}
			if err != nil {
				return err
			}
			defer disk.file.Close()
			image, err := inspectBackupQCOW2(ctx, disk)
			if err != nil {
				return err
			}
			for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
				if !managedBackupBitmap(bitmap.Name) {
					continue
				}
				if bitmap.usable() {
					active++
				} else {
					unusable++
				}
			}
			report.State = backupTrackingState(active, unusable)
			return nil
		default:
			return ErrPowerState
		}
	})
	return report, err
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

func managedBackupBitmap(name string) bool {
	suffix, ok := strings.CutPrefix(name, "bbh-cbt-")
	if !ok {
		return false
	}
	namespace, id, ok := strings.Cut(suffix, "-")
	if !ok || len(namespace) != 16 || !ValidID(id) {
		return false
	}
	_, err := hex.DecodeString(namespace)
	return err == nil
}
