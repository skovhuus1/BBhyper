//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupReady() bool { return false }

func DispatchBackupCreation(context.Context, string, backup.CreationRequest) (backup.CreationStatus, error) {
	return backup.CreationStatus{}, ErrBackupJobUnavailable
}

func RunBackupCreation(context.Context, string) error { return ErrBackupJobUnavailable }
