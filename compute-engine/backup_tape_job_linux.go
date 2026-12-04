package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const (
	backupTapeUnit = "bbhyper-backup-tape@"
	backupTapeJobs = DefinitionsDir + "/.backup-tape"
)

func VMBackupTapeReady() bool {
	return runtimeFile("/etc/systemd/system/"+backupTapeUnit+".service") == nil
}

func DispatchBackupTape(ctx context.Context, id string, input backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
	if !input.Valid() {
		return backup.TapeVolumeStatus{}, ErrBackupJobConflict
	}
	return dispatchBackupJob(ctx, backupTapeJobs, backupTapeUnit, id, input, backup.TapeVolumeStatus{State: "pending"},
		func(status backup.TapeVolumeStatus) bool { return status.State != "pending" && status.Valid(input) })
}

func RunBackupTape(ctx context.Context, id string) error {
	return runBackupJob(ctx, backupTapeJobs, id, backup.TapeVolumeCommand.Valid,
		func(input backup.TapeVolumeCommand, status backup.TapeVolumeStatus) bool {
			return status.State != "pending" && status.Valid(input)
		},
		func(input backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
			receipt, err := backup.RunTapeVolumeCommand(ctx, input)
			if err == nil {
				return backup.TapeVolumeStatus{State: "completed", Receipt: &receipt}, nil
			}
			if errors.Is(err, backup.ErrBusy) || errors.Is(err, unix.EBUSY) || ctx.Err() != nil {
				return backup.TapeVolumeStatus{}, err
			}
			code := tapeOperationError(err)
			if code == "" && errors.Is(err, backup.ErrIntegrity) {
				code = "backup_catalog_integrity"
			}
			if code == "" {
				fmt.Fprintln(os.Stderr, err)
				code = "backup_tape_operation_failed"
			}
			return backup.TapeVolumeStatus{State: "failed", ErrorCode: code}, nil
		})
}

func tapeOperationError(err error) string {
	switch {
	case errors.Is(err, backup.ErrTapeVolumeNeeded):
		return "backup_tape_load_volume"
	case errors.Is(err, backup.ErrTapeWriteProtected):
		return "backup_tape_write_protected"
	case errors.Is(err, backup.ErrTapeSetFull):
		return "backup_tape_capacity"
	case errors.Is(err, backup.ErrTapeDriveUnavailable):
		return "backup_tape_drive_unavailable"
	case errors.Is(err, backup.ErrTapeMedia), errors.Is(err, backup.ErrTapePosition), errors.Is(err, backup.ErrTapeCatalogChanged):
		return "backup_tape_media"
	default:
		return ""
	}
}
