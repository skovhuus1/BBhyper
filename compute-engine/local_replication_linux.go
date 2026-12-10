//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const localReplicationUnit = "bbhyper-vm-local-replication@"
const localReplicationJobs = DefinitionsDir + "/.local-replication-jobs"

var errReplicationRevision = errors.New("the VM revision changed before replication")

func LocalReplicationReady() bool {
	return runtimeFile("/etc/systemd/system/"+localReplicationUnit+".service") == nil
}

func LocalQCOW2ReplicationReady() bool {
	config, err := os.ReadFile("/etc/systemd/system/" + localReplicationUnit + ".service")
	return err == nil && strings.Contains(string(config), " -/var/lib/private -/mnt/bbhyper-backup-volumes\n") &&
		mountedVMDataReady() && backupCBTAvailable()
}

func DispatchLocalReplication(ctx context.Context, id string, input LocalReplicationSpec) (LocalReplicationStatus, error) {
	if !input.Valid() || input.OperationID != id {
		return LocalReplicationStatus{}, ErrBackupJobConflict
	}
	if input.DestinationStoreID != "" && !LocalQCOW2ReplicationReady() {
		return LocalReplicationStatus{}, ErrBackupJobUnavailable
	}
	if _, err := localReplicaLock(input.ReplicaID); err != nil {
		return LocalReplicationStatus{}, err
	}
	return dispatchBackupJob(ctx, localReplicationJobs, localReplicationUnit, id, input, LocalReplicationStatus{State: "pending"},
		func(status LocalReplicationStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunLocalReplicationJob(ctx context.Context, id string) error {
	return runBackupJob(ctx, localReplicationJobs, id,
		func(input LocalReplicationSpec) bool { return input.Valid() && input.OperationID == id },
		func(input LocalReplicationSpec, status LocalReplicationStatus) bool {
			return status.State != "pending" && status.Valid(input)
		},
		func(input LocalReplicationSpec) (LocalReplicationStatus, error) {
			if input.DestinationStoreID != "" {
				return runLocalFileReplication(ctx, input)
			}
			point, err := replicateLocalDiskJob(ctx, input)
			if err == nil {
				return LocalReplicationStatus{State: "completed", Point: &point}, nil
			}
			var code string
			switch {
			case errors.Is(err, errReplicationRevision):
				code = LocalReplicationRevision
			case errors.Is(err, storage.ErrVMReplicationBase):
				code = LocalReplicationBaseMissing
			case errors.Is(err, storage.ErrZFSUnconfirmed):
				return LocalReplicationStatus{}, err
			case errors.Is(err, storage.ErrVMReplicaChanged), errors.Is(err, storage.ErrVMVolumeChanged), errors.Is(err, ErrVMOwnership):
				code = LocalReplicationConflict
			case errors.Is(err, storage.ErrZFSChangeBlocked), errors.Is(err, storage.ErrVMVolumeNotFound), errors.Is(err, os.ErrNotExist):
				code = LocalReplicationUnavailable
			default:
				// With no terminal receipt, systemd can retry the same prepared checkpoint.
				return LocalReplicationStatus{}, err
			}
			return LocalReplicationStatus{State: "failed", ErrorCode: code}, nil
		})
}

func runLocalFileReplication(ctx context.Context, input LocalReplicationSpec) (LocalReplicationStatus, error) {
	point, err := syncLocalQCOW2Replica(ctx, input)
	if err == nil {
		return LocalReplicationStatus{State: "completed", FilePoint: &point}, nil
	}
	var code string
	switch {
	case errors.Is(err, ErrBackupSourceChanged):
		code = LocalReplicationRevision
	case errors.Is(err, ErrPowerState):
		code = LocalReplicationNeedsStop
	case errors.Is(err, errLiveReplicaNeedsRunning):
		code = LocalReplicationNeedsStart
	case errors.Is(err, errLiveReplicaLayout):
		code = LocalReplicationLiveLayout
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		code = LocalReplicationSpace
	case errors.Is(err, ErrReplicaSourceFilesystem), errors.Is(err, backup.ErrLocalBackupStorage), errors.Is(err, syscall.EROFS):
		code = LocalReplicationStore
	case errors.Is(err, backup.ErrIntegrity), errors.Is(err, backup.ErrRepository), errors.Is(err, ErrVMOwnership):
		code = LocalReplicationConflict
	case errors.Is(err, errBackupChunkedUnavailable), errors.Is(err, errBackupInstallationInProgress), errors.Is(err, os.ErrNotExist):
		code = LocalReplicationUnavailable
	default:
		return LocalReplicationStatus{}, err
	}
	return LocalReplicationStatus{State: "failed", ErrorCode: code}, nil
}

type localReplicationCheckpoint struct {
	Source       storage.VMVolumeRef
	SnapshotGUID string
}

func replicateLocalDiskJob(ctx context.Context, input LocalReplicationSpec) (storage.LocalVMReplicaPoint, error) {
	var point storage.LocalVMReplicaPoint
	err := WithLocalReplicaLock(ctx, input.ReplicaID, func() error {
		dir := filepath.Join(localReplicationJobs, input.OperationID)
		var checkpoint localReplicationCheckpoint
		if err := readPrivateJobRecord(dir, "checkpoint.json", &checkpoint); errors.Is(err, os.ErrNotExist) {
			request := input.request()
			captured, err := PrepareLocalSystemDiskReplication(ctx, &request, input.Revision)
			if err != nil {
				return err
			}
			checkpoint = localReplicationCheckpoint{Source: request.Source, SnapshotGUID: captured}
			if err := writePrivateJobRecord(dir, "checkpoint.json", checkpoint); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		request := input.request()
		request.Source = checkpoint.Source
		var err error
		point, err = storage.TransferLocalVMReplication(ctx, request, checkpoint.SnapshotGUID)
		return err
	})
	return point, err
}

func (input LocalReplicationSpec) request() storage.LocalVMReplication {
	return storage.LocalVMReplication{VMID: input.VMID, OperationID: input.OperationID, ReplicaID: input.ReplicaID,
		DestinationPoolGUID: input.DestinationPoolGUID, Base: input.Base}
}

func WithLocalReplicaLock(ctx context.Context, id string, work func() error) error {
	lock, err := localReplicaLock(id)
	if err != nil {
		return err
	}
	return WithDefinitionLock(ctx, lock, true, work)
}

func localReplicaLock(id string) (string, error) {
	if !ValidID(id) {
		return "", ErrBackupJobConflict
	}
	parent := filepath.Join(DefinitionsDir, ".local-replica-locks")
	lock := filepath.Join(parent, id)
	for _, path := range []string{parent, lock} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if !trustedImportDir(path) {
			return "", ErrBackupJobConflict
		}
	}
	return lock, nil
}

// PrepareLocalSystemDiskReplication pins the source while the configuration
// is locked. The caller transfers the resulting immutable snapshot afterward.
func PrepareLocalSystemDiskReplication(ctx context.Context, request *storage.LocalVMReplication, revision string) (string, error) {
	var checkpoint string
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		vm, err := Load(DefinitionsDir, request.VMID)
		if err != nil {
			return err
		}
		if revision != "" && vm.Revision() != revision {
			return errReplicationRevision
		}
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm.ID); err != nil {
			return err
		}
		request.Source = vm.ZFSVolume
		volume, err := storage.ReadVMVolume(ctx, vm.ID, request.Source)
		if err != nil {
			return err
		}
		if volume.SizeBytes != vm.SystemDiskBytes() {
			return storage.ErrVMVolumeChanged
		}
		checkpoint, err = storage.PrepareLocalVMReplication(ctx, *request)
		return err
	})
	return checkpoint, err
}
