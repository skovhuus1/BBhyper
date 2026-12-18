//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const filesystemRestoreUnit = "bbhyper-snapshot-restore@"
const filesystemRestoreUnitPath = "/etc/systemd/system/" + filesystemRestoreUnit + ".service"
const filesystemRestoreJobs = DefinitionsDir + "/.snapshot-restores"

func VMFilesystemSnapshotRestoreReady() bool {
	return runtimeFile(filesystemRestoreUnitPath) == nil && runtimeFile(imageTool) == nil &&
		runtimeFile(diskConverter) == nil && runtimeFile(guestFilesystemNBD) == nil
}

func DispatchFilesystemSnapshotRestore(ctx context.Context, id string, input FilesystemSnapshotRestoreRequest) (FilesystemSnapshotRestoreStatus, error) {
	if id != input.OperationID() || !input.Valid() {
		return FilesystemSnapshotRestoreStatus{}, ErrBackupJobConflict
	}
	status, err := dispatchBackupJob(ctx, filesystemRestoreJobs, filesystemRestoreUnit, id, input, FilesystemSnapshotRestoreStatus{State: "pending"},
		func(status FilesystemSnapshotRestoreStatus) bool {
			return status.State != "pending" && status.Valid(input)
		})
	if err == nil && status.State == "pending" {
		var p SnapshotRestoreProgress
		if readPrivateJobRecord(filepath.Join(filesystemRestoreJobs, id), "progress.json", &p) == nil && p.Valid() {
			status.Progress = &p
		}
	}
	return status, err
}

func RunFilesystemSnapshotRestore(ctx context.Context, id string) error {
	return runBackupJob(ctx, filesystemRestoreJobs, id, func(input FilesystemSnapshotRestoreRequest) bool {
		return id == input.OperationID() && input.Valid()
	}, func(input FilesystemSnapshotRestoreRequest, status FilesystemSnapshotRestoreStatus) bool {
		return status.State != "pending" && status.Valid(input)
	}, func(input FilesystemSnapshotRestoreRequest) (FilesystemSnapshotRestoreStatus, error) {
		report := func(p SnapshotRestoreProgress) {
			// Telemetry is best effort. Only result.json confirms publication.
			_ = savePrivateJobRecord(filepath.Join(filesystemRestoreJobs, id), "progress.json", p, true)
		}
		report(SnapshotRestoreProgress{Stage: "prepare"})
		vm, err := restoreGuestFilesystemVM(ctx, input, report)
		if err != nil {
			if input.ReplaceOperationID != "" {
				// A failed publish may have crossed the exchange boundary. Never seal
				// a failure while a journal still needs reconciliation.
				if _, e := os.Lstat(filepath.Join(DefinitionsDir, backupReplacementName(input.VMID))); !errors.Is(e, os.ErrNotExist) {
					return FilesystemSnapshotRestoreStatus{}, err
				}
			}
			if ctx.Err() != nil {
				return FilesystemSnapshotRestoreStatus{}, ctx.Err()
			}
			return FilesystemSnapshotRestoreStatus{State: "failed", ErrorCode: filesystemRestoreError(err)}, nil
		}
		return FilesystemSnapshotRestoreStatus{State: "completed", Receipt: &FilesystemSnapshotRestoreReceipt{
			FilesystemSnapshotRestoreRequest: input, VirtualBytes: vm.SystemDiskBytes(),
		}}, nil
	})
}

func filesystemRestoreError(err error) string {
	switch {
	case errors.Is(err, ErrModernCPUUnavailable):
		return "vm_modern_cpu_unavailable"
	case errors.Is(err, ErrPowerState):
		return "snapshot_restore_source_running"
	case errors.Is(err, errBackupTargetChanged), errors.Is(err, errFilesystemRestoreSourceChanged), errors.Is(err, ErrBackupSourceChanged):
		return "snapshot_restore_source_changed"
	case errors.Is(err, errFilesystemRestoreGeneration):
		return "snapshot_restore_generation_unavailable"
	case errors.Is(err, ErrImportConflict), errors.Is(err, ErrVMRetired), errors.Is(err, ErrVMStateLayout), errors.Is(err, os.ErrExist):
		return "snapshot_restore_conflict"
	case errors.Is(err, errBackupTargetLayout), errors.Is(err, errBackupTargetProtected), errors.Is(err, errFilesystemRestoreUnsupported), errors.Is(err, ErrVMOwnership), errors.Is(err, ErrImportUnavailable):
		return "snapshot_restore_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "snapshot_restore_source_missing"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "snapshot_restore_failed"
	}
}
