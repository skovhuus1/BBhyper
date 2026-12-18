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

func VMRestoreMountedReplaceReady() bool {
	return VMRestoreReady() && mountedVMDataReady()
}

func VMRestoreDataStores(ctx context.Context) ([]backup.LocalBackupStorage, error) {
	if !VMRestoreMountedReplaceReady() {
		return nil, nil
	}
	return backup.VMDataStoreChoices(ctx)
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
			return vmRestoreResult(ctx, id, input)
		})
}

func restoreResultValid(id string, input backup.RestoreRequest, status backup.RestoreStatus) bool {
	return status.State != "pending" && status.Valid(id, input)
}

func vmRestoreResult(ctx context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	vm, err := restoreRegisteredBackup(ctx, id, input)
	if err != nil {
		if backupRestoreWorkArmed(id, input) {
			return backup.RestoreStatus{}, err
		}
		return backup.RestoreStatus{State: "failed", ErrorCode: backupRestoreError(err)}, nil
	}
	receipt := backup.RestoreReceipt{RestoreRequest: input, VMID: vm.ID, VMName: strings.TrimSpace(vm.Name),
		RestoredAt: time.Now().UTC(), VirtualBytes: vm.SystemDiskBytes()}
	return backup.RestoreStatus{State: "completed", Receipt: &receipt}, nil
}

func hostBackupRestoreOptions(id string, input backup.RestoreRequest) BackupRestoreOptions {
	return BackupRestoreOptions{VMID: input.Destination(id), Name: input.Name,
		NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, AdditionalNetworks: input.AdditionalNetworks,
		ZFSPoolGUID: input.ZFSPoolGUID, DataStorageID: input.DataStorageID,
		ReplaceRevision: input.ReplaceRevision, ConfirmName: input.ConfirmName}
}

// Matching durable state lets a poll reconcile this exact request without the
// source backup after the verified VM state has already been staged.
func backupRestoreWorkArmed(id string, input backup.RestoreRequest) bool {
	if input.VMID == "" {
		return false
	}
	request, err := backupReplacementIdentity(hostBackupRestoreOptions(id, input), input.ManifestSHA256)
	if err != nil {
		return false
	}
	for _, name := range []string{backupReplacementName(input.VMID), completedBackupReplacementName(input.VMID)} {
		var journal backupReplacement
		if readPrivateJobRecord(DefinitionsDir, name, &journal) == nil && journal.Request == request {
			return true
		}
	}
	return false
}

func restoreRegisteredBackup(ctx context.Context, id string, input backup.RestoreRequest) (Definition, error) {
	options := hostBackupRestoreOptions(id, input)
	if input.VMID != "" {
		request, err := backupReplacementIdentity(options, input.ManifestSHA256)
		if err != nil {
			return Definition{}, err
		}
		vm, err := resumeBackupReplacement(ctx, input.VMID, input.ReplaceRevision, request)
		if !errors.Is(err, os.ErrNotExist) {
			return vm, err
		}
	}
	ctx, release, err := backup.WithRepositoryLimits(ctx, input.RepositoryID)
	if err != nil {
		return Definition{}, err
	}
	defer release()
	var repository *backup.Repository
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
	return RestoreLocalVMBackup(ctx, point, options)
}

func backupRestoreError(err error) string {
	switch {
	case errors.Is(err, ErrModernCPUUnavailable):
		return "vm_modern_cpu_unavailable"
	case errors.Is(err, errBackupTargetChanged):
		return "backup_restore_target_changed"
	case errors.Is(err, ErrPowerState):
		return "backup_restore_target_running"
	case errors.Is(err, errBackupTargetProtected):
		return "backup_restore_target_protected"
	case errors.Is(err, errBackupTargetLayout), errors.Is(err, storage.ErrVMVolumeDependents):
		return "backup_restore_target_unsupported"
	case errors.Is(err, ErrVMBackupReplacementInProgress):
		return "backup_restore_replacement_in_progress"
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
	case errors.Is(err, backup.ErrLocalBackupStorage):
		return backup.RestoreDataStorageUnavailable
	case errors.Is(err, errRestoreNoDataDisks):
		return "backup_restore_no_data_disks"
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
