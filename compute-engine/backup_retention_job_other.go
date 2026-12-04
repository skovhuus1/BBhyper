//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupRetentionReady() bool { return false }

func DispatchBackupRetention(context.Context, string, backup.RetentionRequest) (backup.RetentionStatus, error) {
	return backup.RetentionStatus{}, ErrBackupJobUnavailable
}

func RunBackupRetention(context.Context, string) error { return ErrBackupJobUnavailable }
