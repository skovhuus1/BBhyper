//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupCheckReady() bool       { return false }
func VMBackupRemoteCheckReady() bool { return false }

func RunBackupCheckFetch(context.Context, string) error { return ErrBackupJobUnavailable }

func RunRemoteBackupCheck(context.Context, string) error { return ErrBackupJobUnavailable }

func ReleaseBackupCheckDownload(context.Context, string) error { return ErrBackupJobUnavailable }

func DispatchBackupCheck(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	return backup.RestoreCheckStatus{}, ErrBackupJobUnavailable
}

func RunBackupCheck(context.Context, string) error { return ErrBackupJobUnavailable }
