//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupCheckReady() bool { return false }

func DispatchBackupCheck(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	return backup.RestoreCheckStatus{}, ErrBackupJobUnavailable
}

func RunBackupCheck(context.Context, string) error { return ErrBackupJobUnavailable }
