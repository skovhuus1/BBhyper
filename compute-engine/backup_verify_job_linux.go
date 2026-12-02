package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"virtualization-platform/backup-engine"
)

const backupVerifyUnit = "bbhyper-backup-verify@"
const backupVerifyJobs = DefinitionsDir + "/.backup-verifications"

var ErrBackupVerifyUnavailable = errors.New("backup verification service is unavailable")
var ErrBackupVerifyConflict = errors.New("backup verification identifier is already in use")

func DispatchBackupVerification(ctx context.Context, id string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	var status backup.VerificationStatus
	if !ValidID(id) || !input.Valid() {
		return status, ErrBackupVerifyConflict
	}
	if err := runtimeFile("/etc/systemd/system/" + backupVerifyUnit + ".service"); err != nil {
		return status, ErrBackupVerifyUnavailable
	}
	dir := backupVerifyJobs
	for _, name := range []string{backupVerifyJobs, filepath.Join(backupVerifyJobs, id)} {
		if err := os.Mkdir(name, 0700); err == nil {
			if err := SyncDefinitions(filepath.Dir(name)); err != nil {
				return status, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return status, err
		}
		if !trustedImportDir(name) {
			return status, ErrBackupVerifyConflict
		}
		dir = name
	}
	err := WithDefinitionLock(ctx, dir, true, func() error {
		var saved backup.VerificationRequest
		switch err := readPrivateJobRecord(dir, "request.json", &saved); {
		case errors.Is(err, os.ErrNotExist):
			if err := writePrivateJobRecord(dir, "request.json", input); err != nil {
				return err
			}
		case err != nil:
			return err
		case saved != input:
			return ErrBackupVerifyConflict
		}
		if err := readPrivateJobRecord(dir, "result.json", &status); err == nil {
			if !status.Valid(input) || status.State == "pending" {
				return ErrBackupVerifyConflict
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", backupVerifyUnit+id+".service")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("queue backup verification: %w: %s", err, output)
		}
		status = backup.VerificationStatus{State: "pending"}
		return nil
	})
	return status, err
}

func RunBackupVerification(ctx context.Context, id string) error {
	dir := filepath.Join(backupVerifyJobs, id)
	if !ValidID(id) || !trustedImportDir(backupVerifyJobs) || !trustedImportDir(dir) {
		return ErrBackupVerifyUnavailable
	}
	return WithDefinitionLock(ctx, backupVerifyJobs, true, func() error {
		var input backup.VerificationRequest
		if err := readPrivateJobRecord(dir, "request.json", &input); err != nil {
			return err
		}
		if !input.Valid() {
			return ErrBackupVerifyConflict
		}
		var status backup.VerificationStatus
		if err := readPrivateJobRecord(dir, "result.json", &status); err == nil {
			if !status.Valid(input) || status.State == "pending" {
				return ErrBackupVerifyConflict
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		receipt, err := backup.VerifyManagedPoint(ctx, input)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			status = backup.VerificationStatus{State: "completed", Receipt: &receipt}
		} else {
			status = backup.VerificationStatus{State: "failed", ErrorCode: backupVerificationError(err)}
		}
		return writePrivateJobRecord(dir, "result.json", status)
	})
}

func backupVerificationError(err error) string {
	switch {
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrManagedRepository):
		return "backup_repository_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	default:
		fmt.Fprintln(os.Stderr, err)
		return "backup_verify_failed"
	}
}
