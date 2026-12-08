package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

const backupRestoreUnit = "bbhyper-backup-restore@"
const backupRestoreJobs = DefinitionsDir + "/.backup-restores"

func VMRestoreReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupRestoreUnit+".service") == nil &&
		runtimeFile(imageTool) == nil && runtimeFile(diskConverter) == nil
}

func DispatchBackupRestore(ctx context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	if !input.Valid() {
		return backup.RestoreStatus{}, ErrBackupJobConflict
	}
	if input.ZFSPoolGUID != "" && !VMRestoreZFSReady() {
		return backup.RestoreStatus{}, ErrBackupJobUnavailable
	}
	unit := backupRestoreUnit
	if input.Offsite {
		if !VMRestoreOffsiteReady() {
			return backup.RestoreStatus{}, ErrBackupJobUnavailable
		}
		unit = backupRestoreOffsiteUnit
	}
	return dispatchBackupJob(ctx, backupRestoreJobs, unit, id, input, backup.RestoreStatus{State: "pending"},
		func(status backup.RestoreStatus) bool { return restoreResultValid(id, input, status) })
}

func RunBackupRestore(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupRestoreJobs, id, backup.RestoreRequest.Valid,
		func(input backup.RestoreRequest, status backup.RestoreStatus) bool {
			return restoreResultValid(id, input, status)
		},
		func(input backup.RestoreRequest) (backup.RestoreStatus, error) {
			if input.Offsite {
				return completeOffsiteVMRestore(ctx, id, input)
			}
			return vmRestoreResult(ctx, id, input), nil
		})
}

func restoreResultValid(id string, input backup.RestoreRequest, status backup.RestoreStatus) bool {
	return status.State != "pending" && status.Valid(id, input)
}

func vmRestoreResult(ctx context.Context, id string, input backup.RestoreRequest) backup.RestoreStatus {
	vm, err := restoreRegisteredBackup(ctx, id, input)
	if err != nil {
		return backup.RestoreStatus{State: "failed", ErrorCode: backupRestoreError(err)}
	}
	receipt := backup.RestoreReceipt{RestoreRequest: input, VMID: vm.ID, VMName: strings.TrimSpace(vm.Name),
		RestoredAt: time.Now().UTC(), VirtualBytes: vm.SystemDiskBytes()}
	return backup.RestoreStatus{State: "completed", Receipt: &receipt}
}

func restoreRegisteredBackup(ctx context.Context, id string, input backup.RestoreRequest) (Definition, error) {
	var repository *backup.Repository
	var err error
	if input.Offsite {
		repository, err = backup.OpenRepository(filepath.Join(backupVMRestoreDownloads, id))
	} else {
		repository, err = backup.OpenRegisteredRepository(input.RepositoryID)
	}
	if err != nil {
		return Definition{}, err
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return Definition{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return Definition{}, backup.ErrIntegrity
	}
	if point.Manifest.VMID == id {
		return Definition{}, ErrBackupJobConflict
	}
	return RestoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: id, Name: input.Name,
		NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, AdditionalNetworks: input.AdditionalNetworks,
		ZFSPoolGUID: input.ZFSPoolGUID})
}

func backupRestoreError(err error) string {
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrSFTPHostKey):
		return "backup_sftp_host_key"
	case errors.Is(err, backup.ErrS3ObjectLock):
		return "backup_s3_object_lock"
	case errors.Is(err, backup.ErrRsyncHostKey):
		return "backup_rsync_host_key"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, ErrBackupJobConflict), errors.Is(err, ErrImportConflict), errors.Is(err, ErrVMRetired),
		errors.Is(err, ErrVMStateLayout), errors.Is(err, os.ErrExist):
		return "backup_restore_conflict"
	case errors.Is(err, network.ErrGroupChanged):
		return "port_group_plan_changed"
	case errors.Is(err, errRestoreNetworkMissing):
		return "vm_network_missing"
	case errors.Is(err, errRestoreNetworkMapping):
		return "backup_restore_network_mapping"
	case errors.Is(err, errRestoreVolumeSize):
		return "backup_restore_zfs_size"
	case errors.Is(err, storage.ErrVMVolumeCapacity):
		return storage.VMStorageCapacity
	case errors.Is(err, storage.ErrVMVolumeChanged), errors.Is(err, storage.ErrVMVolumeNotFound):
		return "vm_zfs_volume_changed"
	case errors.Is(err, storage.ErrZFSPoolNotFound), errors.Is(err, storage.ErrZFSUnavailable), errors.Is(err, storage.ErrZFSChangeBlocked):
		return storage.VMStoragePoolUnavailable
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, ErrImportUnavailable):
		return "vm_firmware_unavailable"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_restore_failed"
	}
}
