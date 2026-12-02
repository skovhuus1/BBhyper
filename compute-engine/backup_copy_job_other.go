//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupCopyReady() bool { return false }

func DispatchBackupCopy(context.Context, string, backup.CopyRequest) (backup.CopyStatus, error) {
	return backup.CopyStatus{}, ErrBackupJobUnavailable
}

func RunBackupCopy(context.Context, string) error { return ErrBackupJobUnavailable }
