package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const backupDiskRestoreUnit = "bbhyper-backup-disk-restore@"
const backupDiskRestoreStorageUnit = "bbhyper-backup-disk-restore-storage@"
const backupDiskRestoreJobs = DefinitionsDir + "/.backup-disk-restores"
const backupDiskRestoreIdentity = "user.bbhyper.restore-request"

func BackupDiskRestoreReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupDiskRestoreUnit+".service") == nil &&
		runtimeFile(diskConverter) == nil && runtimeFile(imageTool) == nil && trustedImportDir(DiskImportInbox)
}

func BackupDiskRestoreStorageReady() bool {
	return BackupDiskRestoreReady() && runtimeFile("/etc/systemd/system/"+backupDiskRestoreStorageUnit+".service") == nil
}

func DispatchBackupDiskRestore(ctx context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	if !input.Valid() {
		return backup.DiskRestoreStatus{}, ErrBackupJobConflict
	}
	if !BackupDiskRestoreReady() {
		return backup.DiskRestoreStatus{}, ErrBackupJobUnavailable
	}
	unit := backupDiskRestoreUnit
	if input.StorageID != "" {
		if !BackupDiskRestoreStorageReady() {
			return backup.DiskRestoreStatus{}, ErrBackupJobUnavailable
		}
		unit = backupDiskRestoreStorageUnit
	}
	if input.Offsite {
		if !BackupDiskRestoreOffsiteReady() {
			return backup.DiskRestoreStatus{}, ErrBackupJobUnavailable
		}
		unit = backupDiskRestoreOffsiteUnit
	}
	return dispatchBackupJob(ctx, backupDiskRestoreJobs, unit, id, input, backup.DiskRestoreStatus{State: "pending"},
		func(status backup.DiskRestoreStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		})
}

func RunBackupDiskRestore(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupDiskRestoreJobs, id, backup.DiskRestoreRequest.Valid,
		func(input backup.DiskRestoreRequest, status backup.DiskRestoreStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
			if input.Offsite {
				return completeOffsiteDiskRestore(ctx, id, input)
			}
			return diskRestoreResult(ctx, id, input), nil
		})
}

func diskRestoreResult(ctx context.Context, id string, input backup.DiskRestoreRequest) backup.DiskRestoreStatus {
	receipt, err := restoreDiskToDestination(ctx, id, input)
	if err != nil {
		return backup.DiskRestoreStatus{State: "failed", ErrorCode: backupDiskRestoreError(err)}
	}
	return backup.DiskRestoreStatus{State: "completed", Receipt: &receipt}
}

func restoreDiskToDestination(ctx context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreReceipt, error) {
	if input.StorageID == "" {
		return restoreDiskToInbox(ctx, id, input, DiskImportInbox)
	}
	destination, err := backup.OpenDiskRestoreStorage(ctx, input.StorageID, true)
	if err != nil {
		return backup.DiskRestoreReceipt{}, err
	}
	defer destination.Dir.Close()
	dirInfo, err := destination.Dir.Stat()
	if err != nil {
		return backup.DiskRestoreReceipt{}, errors.Join(backup.ErrLocalBackupStorage, err)
	}
	confirm := func() error {
		current, err := backup.OpenDiskRestoreStorage(ctx, input.StorageID, false)
		if err != nil {
			return err
		}
		defer current.Dir.Close()
		info, err := current.Dir.Stat()
		if err != nil || !os.SameFile(info, dirInfo) {
			return errors.Join(backup.ErrLocalBackupStorage, err)
		}
		return nil
	}
	// Keep the verified directory open while conversion publishes the new file.
	path := fmt.Sprintf("/proc/self/fd/%d/%s", destination.Dir.Fd(), backup.RestoredDiskName(id))
	receipt, err := restoreDiskToPath(ctx, id, input, path, confirm)
	receipt.StorageName, receipt.Directory = destination.Name, destination.Path
	return receipt, err
}

func restoreDiskToInbox(ctx context.Context, id string, input backup.DiskRestoreRequest, inbox string) (backup.DiskRestoreReceipt, error) {
	if input.StorageID != "" || !trustedImportDir(inbox) {
		return backup.DiskRestoreReceipt{}, ErrBackupJobConflict
	}
	return restoreDiskToPath(ctx, id, input, filepath.Join(inbox, backup.RestoredDiskName(id)), nil)
}

func restoreDiskToPath(ctx context.Context, id string, input backup.DiskRestoreRequest, target string, confirm func() error) (backup.DiskRestoreReceipt, error) {
	if !ValidID(id) || !input.Valid() {
		return backup.DiskRestoreReceipt{}, ErrBackupJobConflict
	}
	name := backup.RestoredDiskName(id)
	stamp := backupDiskRestoreStamp(id, input)
	receipt := backup.DiskRestoreReceipt{DiskRestoreRequest: input, DiskName: name}
	replayed, err := readPublishedBackupDisk(ctx, target, stamp)
	if !errors.Is(err, os.ErrNotExist) {
		if err == nil && confirm != nil {
			err = confirm()
		}
		receipt.RestoredAt, receipt.VirtualBytes = replayed.RestoredAt, replayed.VirtualBytes
		return receipt, err
	}
	repository, err := openBackupDiskRestoreSource(id, input)
	if err != nil {
		return receipt, errors.Join(backup.ErrManagedRepository, err)
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return receipt, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return receipt, backup.ErrIntegrity
	}
	entry, capacity, err := point.Manifest.DiskFile(input.DiskID)
	if err != nil {
		return receipt, err
	}
	result, err := restoreBackupDisk(ctx, point, entry, capacity, backupDiskOutput{
		path: target, confirm: confirm,
		prepare: func(file *os.File) error {
			return unix.Fsetxattr(int(file.Fd()), backupDiskRestoreIdentity, []byte(stamp), unix.XATTR_CREATE)
		},
	})
	if err != nil {
		return receipt, err
	}
	receipt.VirtualBytes, receipt.RestoredAt = result.VirtualBytes, time.Now().UTC()
	return receipt, nil
}

func backupDiskRestoreStamp(id string, input backup.DiskRestoreRequest) string {
	coordinate := id + input.RepositoryID + input.PointID + input.ManifestSHA256 + input.DiskID + input.StorageID
	if input.Offsite {
		coordinate += "/offsite"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(coordinate)))
}

func readPublishedBackupDisk(ctx context.Context, path, stamp string) (backup.DiskRestoreReceipt, error) {
	file, info, err := openImportDisk(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return backup.DiskRestoreReceipt{}, err
		}
		return backup.DiskRestoreReceipt{}, errors.Join(ErrBackupJobConflict, err)
	}
	defer file.Close()
	var stored [64]byte
	count, err := unix.Fgetxattr(int(file.Fd()), backupDiskRestoreIdentity, stored[:])
	if err != nil || info.Uid != 0 || info.Mode&0777 != 0600 || count != len(stored) || string(stored[:]) != stamp {
		return backup.DiskRestoreReceipt{}, ErrBackupJobConflict
	}
	disk, err := inspectImportDisk(ctx, []*os.File{file}, "qcow2", importSource, importSource)
	if err != nil {
		return backup.DiskRestoreReceipt{}, err
	}
	if err := SyncDefinitions(filepath.Dir(path)); err != nil {
		return backup.DiskRestoreReceipt{}, err
	}
	return backup.DiskRestoreReceipt{VirtualBytes: disk.VirtualSize, RestoredAt: time.Unix(info.Ctim.Sec, info.Ctim.Nsec).UTC()}, nil
}

func backupDiskRestoreError(err error) string {
	switch {
	case errors.Is(err, backup.ErrDataDiskMissing):
		return "backup_data_disk_missing"
	case errors.Is(err, ErrBackupJobConflict), errors.Is(err, os.ErrExist):
		return "backup_disk_restore_conflict"
	case errors.Is(err, backup.ErrIntegrity), errors.Is(err, ErrImportChanged):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrSFTPHostKey):
		return "backup_sftp_host_key"
	case errors.Is(err, backup.ErrRsyncHostKey):
		return "backup_rsync_host_key"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, backup.ErrLocalBackupStorage):
		return "backup_disk_restore_storage_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_disk_restore_failed"
	}
}
