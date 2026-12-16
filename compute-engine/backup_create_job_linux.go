package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const backupCreateUnit = "bbhyper-backup-create@"
const backupCreateJobs = DefinitionsDir + "/.backup-creations"

func VMBackupReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupCreateUnit+".service") == nil &&
		runtimeFile(imageTool) == nil && runtimeFile(diskConverter) == nil
}

func DispatchBackupCreation(ctx context.Context, id string, input backup.CreationRequest) (backup.CreationStatus, error) {
	if !input.Valid() {
		return backup.CreationStatus{}, ErrBackupJobConflict
	}
	if input.Live {
		if _, err := localReplicaLock(input.VMID); err != nil {
			return backup.CreationStatus{}, err
		}
	}
	return dispatchBackupJob(ctx, backupCreateJobs, backupCreateUnit, id, input, backup.CreationStatus{State: "pending"},
		func(status backup.CreationStatus) bool { return status.State != "pending" && status.Valid(id, input) })
}

func RunBackupCreation(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupCreateJobs, id, backup.CreationRequest.Valid,
		func(input backup.CreationRequest, status backup.CreationStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input backup.CreationRequest) (backup.CreationStatus, error) {
			ctx, release, err := backup.WithRepositoryLimits(ctx, input.RepositoryID)
			if err != nil {
				return backup.CreationStatus{State: "failed", ErrorCode: backupCreationError(err)}, nil
			}
			defer release()
			repository, err := backup.OpenRegisteredRepository(input.RepositoryID)
			if err != nil {
				return backup.CreationStatus{State: "failed", ErrorCode: backupCreationError(err)}, nil
			}
			defer repository.Close()
			point, err := createScheduledPoint(ctx, repository, id, input)
			if errors.Is(err, backup.ErrBusy) {
				// A console backup can already be writing this repository. Leave
				// the job without a terminal receipt so the agent can retry.
				return backup.CreationStatus{}, err
			}
			if err != nil {
				return backup.CreationStatus{State: "failed", ErrorCode: backupCreationError(err)}, nil
			}
			receipt := backup.CreationReceipt{CreationRequest: input, PointID: point.Manifest.ID,
				ManifestSHA256: point.SHA256, CreatedAt: point.Manifest.CreatedAt, VirtualBytes: point.Manifest.VirtualBytes,
				StoredBytes: point.Manifest.StoredBytes()}
			if disk := point.Manifest.ChunkedDisk; disk != nil {
				receipt.Mode, receipt.BasePointID = disk.Mode, disk.BasePointID
			}
			return backup.CreationStatus{State: "completed", Receipt: &receipt}, nil
		})
}

func backupCreationError(err error) string {
	switch {
	case errors.Is(err, backup.ErrRepositoryCapacity):
		return "backup_repository_capacity"
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, os.ErrExist):
		return "backup_create_conflict"
	case errors.Is(err, ErrBackupSourceChanged):
		return "vm_revision_changed"
	case errors.Is(err, ErrPowerState):
		return "backup_vm_active"
	case errors.Is(err, ErrExportSource), errors.Is(err, ErrVMStateLayout):
		return "backup_vm_no_disk"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_create_failed"
	}
}

// Live captures use the same atomic QMP transaction and immutable manifest
// as local replication. Never convert an open guest disk or stop the VM.
func createScheduledPoint(ctx context.Context, repository *backup.Repository, id string, input backup.CreationRequest) (backup.RecoveryPoint, error) {
	if !input.Live {
		return backupLocalVMRevision(ctx, repository, input.VMID, id, DefinitionsDir, "/var/lib", input.Revision)
	}
	device, err := repository.FilesystemDevice()
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	result, err := replicateLocalQCOW2(ctx, repository, device, input.VMID, id, input.Revision, true)
	if errors.Is(err, errLiveReplicaLayout) || errors.Is(err, errLiveReplicaNeedsRunning) {
		return backup.RecoveryPoint{}, ErrPowerState
	}
	return result.RecoveryPoint, err
}
