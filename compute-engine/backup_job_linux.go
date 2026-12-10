package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
)

func dispatchBackupJob[T any, R any](ctx context.Context, parent, unit, id string, input T, pending R, validResult func(R) bool) (R, error) {
	return dispatchBackupJobLimit(ctx, parent, unit, id, input, pending, validResult, 16*1024)
}

func dispatchBackupJobLimit[T any, R any](ctx context.Context, parent, unit, id string, input T, pending R, validResult func(R) bool, limit int64) (R, error) {
	var result R
	if !ValidID(id) {
		return result, ErrBackupJobConflict
	}
	if err := runtimeFile("/etc/systemd/system/" + unit + ".service"); err != nil {
		return result, ErrBackupJobUnavailable
	}
	dir := filepath.Join(parent, id)
	for _, name := range []string{parent, dir} {
		if err := os.Mkdir(name, 0700); err == nil {
			if err := SyncDefinitions(filepath.Dir(name)); err != nil {
				return result, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return result, err
		}
		if !trustedImportDir(name) {
			return result, ErrBackupJobConflict
		}
	}
	err := WithDefinitionLock(ctx, dir, true, func() error {
		var saved T
		switch err := readPrivateJobRecordLimit(dir, "request.json", &saved, limit); {
		case errors.Is(err, os.ErrNotExist):
			if err := writePrivateJobRecord(dir, "request.json", input); err != nil {
				return err
			}
		case err != nil:
			return err
		case !reflect.DeepEqual(saved, input):
			return ErrBackupJobConflict
		}
		if err := readPrivateJobRecordLimit(dir, "result.json", &result, limit); err == nil {
			if !validResult(result) {
				return ErrBackupJobConflict
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", unit+id+".service")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("queue backup operation: %w: %s", err, output)
		}
		result = pending
		return nil
	})
	return result, err
}

func runBackupJob[T any, R any](ctx context.Context, parent, id string, validInput func(T) bool, validResult func(T, R) bool,
	run func(T) (R, error),
) error {
	return runBackupJobLimit(ctx, parent, id, validInput, validResult, run, 16*1024)
}

func runBackupJobLimit[T any, R any](ctx context.Context, parent, id string, validInput func(T) bool, validResult func(T, R) bool,
	run func(T) (R, error), limit int64,
) error {
	dir := filepath.Join(parent, id)
	if !ValidID(id) || !trustedImportDir(parent) || !trustedImportDir(dir) {
		return ErrBackupJobUnavailable
	}
	return WithDefinitionLock(ctx, parent, true, func() error {
		var input T
		if err := readPrivateJobRecordLimit(dir, "request.json", &input, limit); err != nil {
			return err
		}
		if !validInput(input) {
			return ErrBackupJobConflict
		}
		var status R
		if err := readPrivateJobRecordLimit(dir, "result.json", &status, limit); err == nil {
			if !validResult(input, status) {
				return ErrBackupJobConflict
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		status, err := run(input)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validResult(input, status) {
			return ErrBackupJobConflict
		}
		return writePrivateJobRecord(dir, "result.json", status)
	})
}
