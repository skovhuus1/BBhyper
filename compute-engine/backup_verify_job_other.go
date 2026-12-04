//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func DispatchBackupVerification(context.Context, string, backup.VerificationRequest) (backup.VerificationStatus, error) {
	return backup.VerificationStatus{}, ErrBackupJobUnavailable
}

func VMBackupOffsiteVerificationReady() bool { return false }

func RunBackupVerification(context.Context, string, bool) error { return ErrBackupJobUnavailable }
