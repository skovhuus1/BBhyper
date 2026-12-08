//go:build !linux

package compute

import "context"

func BackupMountSessionReady() bool { return false }

func ApplyBackupMountOperation(context.Context, BackupMountOperation) (BackupMountStatus, error) {
	return BackupMountStatus{}, ErrBackupJobUnavailable
}

func RunBackupMountWorker(context.Context, string) error { return ErrBackupJobUnavailable }
