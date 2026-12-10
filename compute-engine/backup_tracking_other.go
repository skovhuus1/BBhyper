//go:build !linux

package compute

import "context"

func VMBackupTrackingReady() bool { return false }

func ReadBackupTracking(_ context.Context, vm Definition) (BackupTrackingReport, error) {
	return BackupTrackingReport{VMID: vm.ID, State: BackupTrackingUnsupported}, nil
}

func ResetBackupTracking(context.Context, string, BackupTrackingReset) (BackupTrackingReport, error) {
	return BackupTrackingReport{}, ErrBackupTrackingUnsupported
}

func VMBackupTrackingWriteMount(context.Context, string, string) (string, error) {
	return "", ErrBackupTrackingUnsupported
}
