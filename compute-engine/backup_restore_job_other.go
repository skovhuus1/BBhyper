//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMRestoreDataStores(context.Context) ([]backup.LocalBackupStorage, error) { return nil, nil }

func VMRestoreMountedReplaceReady() bool { return false }

func VMRestoreReady() bool        { return false }
func VMRestoreOffsiteReady() bool { return false }
func VMRestoreZFSReady() bool     { return false }

func DispatchBackupRestore(context.Context, string, backup.RestoreRequest) (backup.RestoreStatus, error) {
	return backup.RestoreStatus{}, ErrBackupJobUnavailable
}

func RunBackupRestore(context.Context, string) error        { return ErrBackupJobUnavailable }
func RunBackupVMRestoreFetch(context.Context, string) error { return ErrBackupJobUnavailable }

func BackupDiskRestoreReady() bool        { return false }
func BackupDiskRestoreStorageReady() bool { return false }
func BackupDiskRestoreOffsiteReady() bool { return false }

func DispatchBackupDiskRestore(context.Context, string, backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	return backup.DiskRestoreStatus{}, ErrBackupJobUnavailable
}

func RunBackupDiskRestore(context.Context, string) error      { return ErrBackupJobUnavailable }
func RunBackupDiskRestoreFetch(context.Context, string) error { return ErrBackupJobUnavailable }
