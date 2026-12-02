package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"virtualization-platform/backup-engine"
)

const backupCheckUnit = "bbhyper-backup-check@"
const backupCheckJobs = DefinitionsDir + "/.backup-checks"

func VMBackupCheckReady() bool {
	if runtimeFile("/etc/systemd/system/"+backupCheckUnit+".service") != nil || runtimeFile(QEMU) != nil ||
		runtimeFile(diskConverter) != nil || runtimeFile(imageTool) != nil {
		return false
	}
	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	device.Close()
	return true
}

func DispatchBackupCheck(ctx context.Context, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	if !input.Valid() {
		return backup.RestoreCheckStatus{}, ErrBackupJobConflict
	}
	if len(input.Arguments) == 0 {
		input.Arguments = nil
	}
	unit := backupCheckUnit
	if backup.IsManagedOffsiteRepository(input.RepositoryID) {
		unit = backupRemoteCheckUnit
	}
	return dispatchBackupJob(ctx, backupCheckJobs, unit, id, input, backup.RestoreCheckStatus{State: "pending"},
		func(status backup.RestoreCheckStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		})
}

func RunBackupCheck(ctx context.Context, id string) error {
	return runManagedBackupCheck(ctx, id, checkRegisteredBackup)
}

func runManagedBackupCheck(ctx context.Context, id string, check func(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error)) error {
	return runBackupJob(ctx, backupCheckJobs, id, backup.RestoreCheckRequest.Valid,
		func(input backup.RestoreCheckRequest, status backup.RestoreCheckStatus) bool {
			return status.State != "pending" && status.Valid(id, input)
		},
		func(input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
			return check(ctx, id, input)
		})
}

func checkRegisteredBackup(ctx context.Context, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	unavailable := func(code string) (backup.RestoreCheckStatus, error) {
		return backup.RestoreCheckStatus{State: "failed", ErrorCode: code}, nil
	}
	repository, err := backup.OpenRegisteredRepository(input.RepositoryID)
	if err != nil {
		return unavailable(restoreCheckFailure(err, ""))
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return unavailable(restoreCheckFailure(err, ""))
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return unavailable("backup_catalog_integrity")
	}

	report, err := repository.LoadRestoreReport(point, id)
	if errors.Is(err, os.ErrNotExist) {
		if !VMBackupCheckReady() {
			return unavailable("backup_check_unavailable")
		}
		report = executeBackupCheck(ctx, id, input, point)
		if ctx.Err() != nil {
			return backup.RestoreCheckStatus{}, ctx.Err()
		}
		if err := repository.SaveRestoreReport(report); err != nil {
			return backup.RestoreCheckStatus{}, fmt.Errorf("save restore check report: %w", err)
		}
	} else if err != nil {
		return backup.RestoreCheckStatus{}, fmt.Errorf("read saved restore check report: %w", err)
	}
	return backupCheckStatus(report), nil
}

func executeBackupCheck(ctx context.Context, id string, input backup.RestoreCheckRequest, point *backup.Point) backup.RestoreReport {
	report, _ := executeLocalRestoreCheck(ctx, point, restoreCheckWork, id, RestoreCheckOptions{
		Timeout: time.Duration(input.TimeoutSeconds) * time.Second, Application: input.Application, Arguments: input.Arguments,
	})
	return report
}

func backupCheckStatus(report backup.RestoreReport) backup.RestoreCheckStatus {
	report.Error = ""
	if report.ErrorCode != "" {
		return backup.RestoreCheckStatus{State: "failed", Report: &report, ErrorCode: report.ErrorCode}
	}
	return backup.RestoreCheckStatus{State: "completed", Report: &report}
}
