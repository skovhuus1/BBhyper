package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const backupFilePrepareUnit = "bbhyper-backup-file-prepare@"
const backupFilePrepareJobs = DefinitionsDir + "/.backup-file-preparations"
const backupFilePrepareCache = "/var/lib/bbhyper/file-recovery-downloads"
const backupFileExpiryTimer = "bbhyper-backup-file-expiry.timer"

func BackupFilePreparationReady() bool {
	return RecoveryDiskFileBrowserReady() &&
		runtimeFile("/etc/systemd/system/"+backupFilePrepareUnit+".service") == nil &&
		backupFileExpiryEnabled()
}

func backupFileExpiryEnabled() bool {
	path, err := os.Readlink("/etc/systemd/system/timers.target.wants/" + backupFileExpiryTimer)
	return err == nil && (path == "/etc/systemd/system/"+backupFileExpiryTimer || path == "../"+backupFileExpiryTimer)
}

func validBackupFilePreparation(input backup.VerificationRequest) bool {
	return input.Valid() && input.Offsite
}

func DispatchBackupFilePreparation(ctx context.Context, id string, input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
	if !validBackupFilePreparation(input) {
		return backup.FilePreparationStatus{}, ErrBackupJobConflict
	}
	if !BackupFilePreparationReady() {
		return backup.FilePreparationStatus{}, ErrBackupJobUnavailable
	}
	return dispatchBackupJob(ctx, backupFilePrepareJobs, backupFilePrepareUnit, id, input, backup.FilePreparationStatus{State: "pending"},
		func(status backup.FilePreparationStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		})
}

func RunBackupFilePreparation(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupFilePrepareJobs, id, validBackupFilePreparation,
		func(input backup.VerificationRequest, status backup.FilePreparationStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
			cache := filepath.Join(backupFilePrepareCache, id)
			if err := os.Mkdir(cache, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return backup.FilePreparationStatus{}, err
			}
			dir, err := lockBackupFileCache(cache, unix.LOCK_EX)
			if err != nil {
				return backup.FilePreparationStatus{}, err
			}
			defer dir.Close()
			receipt, err := prepareBackupFileCache(ctx, dir.Name(), id, input)
			if err == nil {
				return backup.FilePreparationStatus{State: "completed", Receipt: &receipt}, nil
			}
			if ctx.Err() != nil {
				return backup.FilePreparationStatus{}, ctx.Err()
			}
			code := backupVerificationError(err)
			if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
				code = "vm_disk_capacity"
			}
			if err := os.RemoveAll(cache); err != nil {
				fmt.Fprintln(os.Stderr, "clean failed offsite file preparation:", err)
				code = "backup_file_preparation_cleanup_failed"
			}
			return backup.FilePreparationStatus{State: "failed", ErrorCode: code}, nil
		})
}

func prepareBackupFileCache(ctx context.Context, path, id string, input backup.VerificationRequest) (backup.FilePreparationReceipt, error) {
	var receipt backup.FilePreparationReceipt
	err := readPrivateJobRecord(path, "receipt.json", &receipt)
	if !errors.Is(err, os.ErrNotExist) {
		if err == nil && !receipt.Valid(id, input) {
			err = backup.ErrIntegrity
		}
		return receipt, err
	}
	// The cache lease protects cleanup. The child repository keeps its own writer lock.
	repository := filepath.Join(path, "repository")
	if err := stageVerifiedOffsiteBackup(ctx, repository, input); err != nil {
		return receipt, err
	}
	repo, err := backup.OpenRepository(repository)
	if err != nil {
		return receipt, err
	}
	defer repo.Close()
	point, err := repo.OpenPoint(input.PointID)
	if err != nil {
		return receipt, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return receipt, backup.ErrIntegrity
	}
	now := time.Now().UTC()
	receipt = backup.FilePreparationReceipt{VerificationRequest: input, ID: id, PreparedAt: now,
		ExpiresAt: now.Add(backup.FilePreparationLifetime), Disks: point.Manifest.VerifiedDiskLayout()}
	return receipt, writePrivateJobRecord(path, "receipt.json", receipt)
}

func lockBackupFileCache(path string, mode int) (*os.File, error) {
	if !trustedImportDir(filepath.Dir(path)) || !trustedImportDir(path) {
		return nil, os.ErrNotExist
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), path)
	if err := unix.Flock(fd, mode|unix.LOCK_NB); err != nil {
		dir.Close()
		return nil, err
	}
	held, statErr := dir.Stat()
	current, pathErr := os.Lstat(path)
	if statErr != nil || pathErr != nil || !os.SameFile(held, current) {
		dir.Close()
		return nil, os.ErrNotExist
	}
	return dir, nil
}

func openPreparedBackupFiles(id string, input backup.VerificationRequest) (*os.File, error) {
	if !ValidID(id) || !validBackupFilePreparation(input) {
		return nil, ErrRecoveryBackupStageExpired
	}
	dir, err := lockBackupFileCache(filepath.Join(backupFilePrepareCache, id), unix.LOCK_SH)
	if err != nil {
		return nil, ErrRecoveryBackupStageExpired
	}
	var receipt backup.FilePreparationReceipt
	if err := readPrivateJobRecord(dir.Name(), "receipt.json", &receipt); err != nil ||
		!receipt.Valid(id, input) || !time.Now().Before(receipt.ExpiresAt) {
		dir.Close()
		return nil, ErrRecoveryBackupStageExpired
	}
	return dir, nil
}

func ExpireBackupFilePreparations() error {
	return expireBackupFileCache(backupFilePrepareCache, time.Now())
}

func expireBackupFileCache(root string, now time.Time) error {
	if !trustedImportDir(root) {
		return os.ErrPermission
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var failure error
	for _, entry := range entries {
		if !entry.IsDir() || !ValidID(entry.Name()) {
			continue
		}
		dir, err := lockBackupFileCache(filepath.Join(root, entry.Name()), unix.LOCK_EX)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.EWOULDBLOCK) {
			continue
		}
		if err != nil {
			failure = errors.Join(failure, err)
			continue
		}
		info, infoErr := dir.Stat()
		var receipt backup.FilePreparationReceipt
		if infoErr == nil {
			deadline := info.ModTime().Add(time.Hour)
			if err := readPrivateJobRecord(dir.Name(), "receipt.json", &receipt); err == nil &&
				receipt.Valid(entry.Name(), receipt.VerificationRequest) {
				deadline = receipt.ExpiresAt
			}
			if !now.Before(deadline) {
				failure = errors.Join(failure, os.RemoveAll(dir.Name()))
			}
		}
		failure = errors.Join(failure, infoErr, dir.Close())
	}
	return failure
}
