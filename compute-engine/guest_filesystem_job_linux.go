//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const filesystemSnapshotJobs = DefinitionsDir + "/.snapshot-jobs"

func VMFilesystemSnapshotsReady() bool {
	return runtimeFile(guestFilesystemUnitPath) == nil
}

func DispatchFilesystemSnapshot(ctx context.Context, id string, input FilesystemSnapshotRequest) (FilesystemSnapshotStatus, error) {
	if !input.Valid() {
		return FilesystemSnapshotStatus{}, ErrBackupJobConflict
	}
	return dispatchBackupJob(ctx, filesystemSnapshotJobs, guestFilesystemUnit, id, input, FilesystemSnapshotStatus{State: "pending"},
		func(status FilesystemSnapshotStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		})
}

func runManagedFilesystemSnapshot(ctx context.Context, id string) error {
	return runBackupJob(ctx, filesystemSnapshotJobs, id, FilesystemSnapshotRequest.Valid,
		func(input FilesystemSnapshotRequest, status FilesystemSnapshotStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input FilesystemSnapshotRequest) (FilesystemSnapshotStatus, error) {
			job := filesystemSnapshotJob{vm: input.VMID, operation: id, plan: input.PlanID, keep: input.Keep, revision: input.Revision}
			if err := runGuestFilesystemSnapshot(ctx, job); err != nil {
				if ctx.Err() != nil {
					return FilesystemSnapshotStatus{}, ctx.Err()
				}
				return FilesystemSnapshotStatus{State: "failed", ErrorCode: filesystemSnapshotErrorCode(err)}, nil
			}
			receipt := FilesystemSnapshotReceipt{FilesystemSnapshotRequest: input, OperationID: id, Snapshot: filesystemSnapshotName(id)}
			return FilesystemSnapshotStatus{State: "completed", Receipt: &receipt}, nil
		})
}

func recoverManagedFilesystemSnapshot(ctx context.Context, id string) error {
	dir := filepath.Join(filesystemSnapshotJobs, id)
	if !trustedImportDir(filesystemSnapshotJobs) || !trustedImportDir(dir) {
		return ErrBackupJobUnavailable
	}
	var input FilesystemSnapshotRequest
	if err := readPrivateJobRecord(dir, "request.json", &input); err != nil {
		return err
	}
	if !input.Valid() {
		return ErrBackupJobConflict
	}
	return recoverGuestFilesystemSnapshot(ctx, input.VMID, id)
}

func filesystemSnapshotErrorCode(err error) string {
	switch {
	case errors.Is(err, errFilesystemSnapshotRevision):
		return "vm_revision_changed"
	case errors.Is(err, os.ErrNotExist):
		return "snapshot_vm_not_found"
	case errors.Is(err, errFilesystemSnapshotUnavailable), errors.Is(err, ErrVMOwnership):
		return "snapshot_guest_unavailable"
	case errors.Is(err, errFilesystemRotationConflict):
		return "snapshot_rotation_conflict"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "snapshot_failed"
	}
}
