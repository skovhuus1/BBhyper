//go:build !linux

package compute

import "context"

func VMBackupTrackingReady() bool { return false }

func ReadBackupTracking(_ context.Context, vm Definition) (BackupTrackingReport, error) {
	return BackupTrackingReport{VMID: vm.ID, State: BackupTrackingUnsupported}, nil
}
