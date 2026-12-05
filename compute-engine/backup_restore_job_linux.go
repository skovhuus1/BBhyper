package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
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
	return dispatchBackupJob(ctx, backupRestoreJobs, backupRestoreUnit, id, input, backup.RestoreStatus{State: "pending"},
		func(status backup.RestoreStatus) bool { return status.State != "pending" && status.Valid(id, input) })
}

func RunBackupRestore(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupRestoreJobs, id, backup.RestoreRequest.Valid,
		func(input backup.RestoreRequest, status backup.RestoreStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input backup.RestoreRequest) (backup.RestoreStatus, error) {
			vm, err := restoreRegisteredBackup(ctx, id, input)
			if err != nil {
				return backup.RestoreStatus{State: "failed", ErrorCode: backupRestoreError(err)}, nil
			}
			receipt := backup.RestoreReceipt{RestoreRequest: input, VMID: vm.ID, VMName: strings.TrimSpace(vm.Name),
				RestoredAt: time.Now().UTC(), VirtualBytes: vm.SystemDiskBytes()}
			return backup.RestoreStatus{State: "completed", Receipt: &receipt}, nil
		})
}

func restoreRegisteredBackup(ctx context.Context, id string, input backup.RestoreRequest) (Definition, error) {
	repository, err := backup.OpenRegisteredRepository(input.RepositoryID)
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
		NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, AdditionalNetworks: input.AdditionalNetworks})
}

func backupRestoreError(err error) string {
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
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
