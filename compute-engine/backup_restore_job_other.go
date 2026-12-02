//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMRestoreReady() bool { return false }

func DispatchBackupRestore(context.Context, string, backup.RestoreRequest) (backup.RestoreStatus, error) {
	return backup.RestoreStatus{}, ErrBackupJobUnavailable
}

func RunBackupRestore(context.Context, string) error { return ErrBackupJobUnavailable }
