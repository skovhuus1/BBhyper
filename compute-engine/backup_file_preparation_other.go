//go:build !linux

package compute

import (
	"context"
	"virtualization-platform/backup-engine"
)

func BackupFilePreparationReady() bool { return false }

func DispatchBackupFilePreparation(context.Context, string, backup.VerificationRequest) (backup.FilePreparationStatus, error) {
	return backup.FilePreparationStatus{}, ErrBackupJobUnavailable
}

func RunBackupFilePreparation(context.Context, string) error { return ErrBackupJobUnavailable }
func ExpireBackupFilePreparations() error                    { return ErrBackupJobUnavailable }
