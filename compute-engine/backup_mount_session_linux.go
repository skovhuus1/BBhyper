package compute

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"virtualization-platform/backup-engine"
)

const backupMountProgram = "/usr/lib/bbhyper/bbhyper-compute"
const backupMountDescription = "BBHyper verified backup mount "
const backupMountLifetime = 15 * time.Minute

func BackupMountSessionReady() bool {
	fuse, err := os.Stat("/dev/fuse")
	return err == nil && fuse.Mode()&os.ModeCharDevice != 0 &&
		runtimeFile(guestmount) == nil && runtimeFile(backupMountProgram) == nil && RecoveryDiskFileBrowserReady()
}

func ApplyBackupMountOperation(ctx context.Context, operation BackupMountOperation) (BackupMountStatus, error) {
	if !BackupMountSessionReady() {
		return BackupMountStatus{}, ErrBackupJobUnavailable
	}
	return applyBackupMountOperation(ctx, operation, backupMountProgram, backupMountLifetime)
}

func applyBackupMountOperation(ctx context.Context, operation BackupMountOperation, program string, lifetime time.Duration) (BackupMountStatus, error) {
	if !operation.Valid() {
		return BackupMountStatus{}, ErrBackupJobConflict
	}
	unit := backupMountUnitPrefix + operation.ID + ".service"
	state, description, err := readBackupMountUnit(ctx, unit, operation.ID)
	if err != nil {
		return state, err
	}
	switch operation.Action {
	case "status":
		return state, nil
	case "stop":
		if state.State == "idle" || state.State == "failed" || state.State == "expired" {
			return state, nil
		}
		control := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-ask-password", "--no-block", "stop", unit)
		if output, err := control.CombinedOutput(); err != nil {
			if latest, _, probeErr := readBackupMountUnit(ctx, unit, operation.ID); probeErr == nil && latest.State == "idle" {
				return latest, nil
			}
			return BackupMountStatus{}, fmt.Errorf("stop backup mount: %w: %s", err, output)
		}
		return BackupMountStatus{State: "stopping"}, nil
	}
	input, err := json.Marshal(operation)
	if err != nil {
		return BackupMountStatus{}, err
	}
	expected := fmt.Sprintf("%s%x", backupMountDescription, sha256.Sum256(input))
	switch state.State {
	case "mounted", "preparing":
		if description != expected {
			return BackupMountStatus{}, ErrBackupJobConflict
		}
		return state, nil
	case "stopping":
		return BackupMountStatus{}, ErrBackupJobConflict
	case "failed", "expired":
		// A failed transient unit stays available for inspection until retry.
		_ = exec.CommandContext(ctx, "/usr/bin/systemctl", "reset-failed", unit).Run()
	}
	// The FUSE mount is for local administrators. The worker shares the host's
	// mount namespace while the image tools isolate virtual disk access.
	dispatch := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--no-ask-password", "--no-block",
		"--expand-environment=no", "--unit="+unit, "--description="+expected,
		"--property=Type=notify", "--property=NotifyAccess=main", "--property=UMask=0077",
		"--property=RuntimeDirectory="+backupMountUnitPrefix+operation.ID, "--property=RuntimeDirectoryMode=0700",
		"--property=TimeoutStartSec=15min", "--property=TimeoutStopSec=15s", "--property=KillMode=mixed",
		"--property=RuntimeMaxSec="+lifetime.String(), "--", program, "backup-mount-worker", base64.RawURLEncoding.EncodeToString(input))
	if output, err := dispatch.CombinedOutput(); err != nil {
		latest, token, readErr := readBackupMountUnit(ctx, unit, operation.ID)
		if readErr == nil && (latest.State == "preparing" || latest.State == "mounted") {
			if token != expected {
				return BackupMountStatus{}, ErrBackupJobConflict
			}
			return latest, nil
		}
		return BackupMountStatus{}, fmt.Errorf("queue backup mount: %w: %s", err, output)
	}
	return BackupMountStatus{State: "preparing"}, nil
}

func readBackupMountUnit(ctx context.Context, unit, id string) (BackupMountStatus, string, error) {
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=LoadState,ActiveState,Description,StatusText,Result", unit)
	output, err := command.Output()
	values := make(map[string]string, 5)
	for line := range strings.SplitSeq(string(output), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			values[key] = value
		}
	}
	if values["LoadState"] == "not-found" && values["ActiveState"] == "inactive" {
		return BackupMountStatus{State: "idle"}, "", nil
	}
	if err != nil {
		return BackupMountStatus{}, "", err
	}
	description := values["Description"]
	if !strings.HasPrefix(description, backupMountDescription) {
		return BackupMountStatus{}, "", ErrBackupJobConflict
	}
	switch values["ActiveState"] {
	case "inactive":
		return BackupMountStatus{State: "idle"}, description, nil
	case "activating":
		return BackupMountStatus{State: "preparing"}, description, nil
	case "deactivating":
		return BackupMountStatus{State: "stopping"}, description, nil
	case "active":
		var selection BackupMountSelection
		data, err := base64.RawURLEncoding.DecodeString(values["StatusText"])
		if err != nil || json.Unmarshal(data, &selection) != nil || !selection.Valid() {
			return BackupMountStatus{}, description, ErrBackupJobUnavailable
		}
		return BackupMountStatus{State: "mounted", Mountpoint: backupMountWork(id) + "/disk",
			DiskID: selection.DiskID, Device: selection.Device}, description, nil
	case "failed":
		code := values["StatusText"]
		if values["Result"] == "timeout" {
			var selection BackupMountSelection
			if data, err := base64.RawURLEncoding.DecodeString(code); err == nil &&
				json.Unmarshal(data, &selection) == nil && selection.Valid() {
				return BackupMountStatus{State: "expired"}, description, nil
			}
		}
		status := BackupMountStatus{State: "failed", ErrorCode: code}
		if !status.Valid(id) {
			status.ErrorCode = "backup_mount_failed"
		}
		return status, description, nil
	}
	return BackupMountStatus{}, description, ErrBackupJobUnavailable
}

func RunBackupMountWorker(ctx context.Context, encoded string) error {
	if os.Geteuid() != 0 || len(encoded) > 4000 {
		return os.ErrPermission
	}
	input, err := base64.RawURLEncoding.DecodeString(encoded)
	var operation BackupMountOperation
	if err != nil || json.Unmarshal(input, &operation) != nil || !operation.Valid() || operation.Action != "start" {
		return ErrBackupJobConflict
	}
	work := backupMountWork(operation.ID)
	if !trustedImportDir(work) {
		return os.ErrPermission
	}
	socket := os.Getenv("NOTIFY_SOCKET")
	if !strings.HasPrefix(socket, "/") && !strings.HasPrefix(socket, "@") {
		return errors.New("backup mount worker requires a systemd notification socket")
	}
	notify, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer notify.Close()
	selected := *operation.Selection
	err = withBackupFilePoint(selected.Source, selected.OffsiteStageID, func(point *backup.Point) error {
		return mountBackupDiskReadOnly(ctx, point, selected.DiskID, selected.Device, work, func(string) error {
			body, err := json.Marshal(selected)
			if err != nil {
				return err
			}
			if err := notify.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
				return err
			}
			_, err = notify.Write([]byte("READY=1\nSTATUS=" + base64.RawURLEncoding.EncodeToString(body)))
			return err
		})
	})
	if err != nil && err == ctx.Err() {
		return nil
	}
	if err != nil && ctx.Err() == nil {
		_ = notify.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = notify.Write([]byte("STATUS=" + backupMountFailure(err)))
	}
	return err
}

func backupMountFailure(err error) string {
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, ErrRecoveryBackupPointMissing):
		return "backup_catalog_missing"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, backup.ErrDataDiskMissing):
		return "backup_data_disk_missing"
	case errors.Is(err, ErrRecoveryBackupStageExpired):
		return "backup_file_preparation_expired"
	default:
		return "backup_mount_failed"
	}
}
