//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupTapeReady() bool { return false }

func DispatchBackupTape(context.Context, string, backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
	return backup.TapeVolumeStatus{}, ErrBackupJobConflict
}

func RunBackupTape(context.Context, string) error { return ErrBackupJobConflict }
