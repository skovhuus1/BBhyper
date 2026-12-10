package compute

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"virtualization-platform/backup-engine"
)

const replicaRestoreCheckUnit = "bbhyper-replica-restore-check@"
const replicaRestoreCheckJobs = DefinitionsDir + "/.replica-restore-checks"

func VMReplicaRestoreCheckReady() bool {
	return VMBackupCheckReady() && runtimeFile("/etc/systemd/system/"+replicaRestoreCheckUnit+".service") == nil
}

func DispatchReplicaRestoreCheck(ctx context.Context, id string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	if !input.Valid() {
		return backup.ReplicaRestoreCheckStatus{}, ErrBackupJobConflict
	}
	if len(input.Arguments) == 0 {
		input.Arguments = nil
	}
	pending := backup.ReplicaRestoreCheckStatus{RestoreCheckStatus: backup.RestoreCheckStatus{State: "pending"}}
	return dispatchBackupJob(ctx, replicaRestoreCheckJobs, replicaRestoreCheckUnit, id, input, pending,
		func(status backup.ReplicaRestoreCheckStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		})
}

func RunReplicaRestoreCheck(ctx context.Context, id string) error {
	return runBackupJob(ctx, replicaRestoreCheckJobs, id, backup.ReplicaRestoreCheckRequest.Valid,
		func(input backup.ReplicaRestoreCheckRequest, status backup.ReplicaRestoreCheckStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		}, func(input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
			return checkReplicaRestore(ctx, id, input)
		})
}

func checkReplicaRestore(ctx context.Context, id string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	failed := func(code string) (backup.ReplicaRestoreCheckStatus, error) {
		return backup.ReplicaRestoreCheckStatus{RestoreCheckStatus: backup.RestoreCheckStatus{State: "failed", ErrorCode: code}}, nil
	}
	// The service owns this short UNIX socket directory independently of datastore paths.
	runtime := filepath.Join("/run", "bbh-replica-"+id)
	if !VMReplicaRestoreCheckReady() || !trustedImportDir(runtime) {
		return failed("backup_check_unavailable")
	}
	host, err := lockRestoreCheckDirectory(replicaExerciseHostLock)
	if err != nil {
		return failed("backup_check_unavailable")
	}
	defer host.Close()
	lease, err := backup.BeginNativeDataTransfer()
	if err != nil {
		return backup.ReplicaRestoreCheckStatus{}, err
	}
	defer lease.Close()
	repository, _, err := backup.OpenLocalDiskReplica(ctx, input.StoreID, input.VMID, input.ReplicaID, false)
	if errors.Is(err, backup.ErrLocalBackupStorage) {
		return failed("backup_repository_unavailable")
	}
	if err != nil {
		return failed(restoreCheckFailure(err, ""))
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return failed(restoreCheckFailure(err, ""))
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 || point.Manifest.VMID != input.VMID || point.Manifest.ChunkedDisk == nil {
		return failed("backup_catalog_integrity")
	}
	mount, err := backup.VMStoreWriteMount(ctx, input.StoreID)
	if err != nil {
		return failed("backup_repository_unavailable")
	}
	report, _ := executeLocalRestoreCheck(ctx, point, filepath.Join(mount, ".bbhyper-replica-exercises"), id, RestoreCheckOptions{
		Timeout: time.Duration(input.TimeoutSeconds) * time.Second, Application: input.Application,
		Arguments: input.Arguments, withoutNIC: true, runtimePath: runtime,
	})
	if err := ctx.Err(); err != nil {
		return backup.ReplicaRestoreCheckStatus{}, err
	}
	return backup.ReplicaRestoreCheckStatus{
		RestoreCheckStatus: backupCheckStatus(report),
		CapturedAt:         point.Manifest.CreatedAt,
		ActualRPOSeconds:   backup.RecoverySeconds(point.Manifest.CreatedAt, report.StartedAt),
		ActualRTOSeconds:   backup.RecoverySeconds(report.StartedAt, report.ReadyAt),
	}, nil
}
