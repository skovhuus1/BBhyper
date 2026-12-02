//go:build !linux

package compute

import (
	"context"
	"errors"

	"virtualization-platform/backup-engine"
)

var ErrBackupVerifyUnavailable = errors.New("backup verification service is unavailable")
var ErrBackupVerifyConflict = errors.New("backup verification identifier is already in use")

func DispatchBackupVerification(context.Context, string, backup.VerificationRequest) (backup.VerificationStatus, error) {
	return backup.VerificationStatus{}, ErrBackupVerifyUnavailable
}

func RunBackupVerification(context.Context, string) error { return ErrBackupVerifyUnavailable }
