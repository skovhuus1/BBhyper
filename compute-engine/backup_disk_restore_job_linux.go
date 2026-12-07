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
const backupDiskRestoreJobs = DefinitionsDir + "/.backup-disk-restores"
const backupDiskRestoreIdentity = "user.bbhyper.restore-request"

func BackupDiskRestoreReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupDiskRestoreUnit+".service") == nil &&
		runtimeFile(diskConverter) == nil && runtimeFile(imageTool) == nil && trustedImportDir(DiskImportInbox)
}

func DispatchBackupDiskRestore(ctx context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	if !input.Valid() {
		return backup.DiskRestoreStatus{}, ErrBackupJobConflict
	}
	if !BackupDiskRestoreReady() {
		return backup.DiskRestoreStatus{}, ErrBackupJobUnavailable
	}
	return dispatchBackupJob(ctx, backupDiskRestoreJobs, backupDiskRestoreUnit, id, input, backup.DiskRestoreStatus{State: "pending"},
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
			receipt, err := restoreDiskToInbox(ctx, id, input, DiskImportInbox)
			if err != nil {
				return backup.DiskRestoreStatus{State: "failed", ErrorCode: backupDiskRestoreError(err)}, nil
			}
			return backup.DiskRestoreStatus{State: "completed", Receipt: &receipt}, nil
		})
}

func restoreDiskToInbox(ctx context.Context, id string, input backup.DiskRestoreRequest, inbox string) (backup.DiskRestoreReceipt, error) {
	if !ValidID(id) || !input.Valid() || !trustedImportDir(inbox) {
		return backup.DiskRestoreReceipt{}, ErrBackupJobConflict
	}
	name := backup.RestoredDiskName(id)
	target := filepath.Join(inbox, name)
	stamp := fmt.Sprintf("%x", sha256.Sum256([]byte(id+input.RepositoryID+input.PointID+input.ManifestSHA256+input.DiskID)))
	receipt := backup.DiskRestoreReceipt{DiskRestoreRequest: input, DiskName: name}
	replayed, err := readPublishedBackupDisk(ctx, target, stamp)
	if !errors.Is(err, os.ErrNotExist) {
		receipt.RestoredAt, receipt.VirtualBytes = replayed.RestoredAt, replayed.VirtualBytes
		return receipt, err
	}
	repository, err := backup.OpenRegisteredRepository(input.RepositoryID)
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
	result, err := restoreBackupDisk(ctx, point, entry, capacity, target, func(file *os.File) error {
		return unix.Fsetxattr(int(file.Fd()), backupDiskRestoreIdentity, []byte(stamp), unix.XATTR_CREATE)
	})
	if err != nil {
		return receipt, err
	}
	receipt.VirtualBytes, receipt.RestoredAt = result.VirtualBytes, time.Now().UTC()
	return receipt, nil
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
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_disk_restore_failed"
	}
}
