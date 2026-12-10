//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"virtualization-platform/storage-engine"
)

const storageMoveJobUnit = "bbhyper-vm-storage-move@"
const storageMoveJobs = DefinitionsDir + "/.storage-moves"

type storageMoveRecord struct {
	StorageMoveStatus
	Generation  uint32 `json:"generation,omitempty"`
	CancelTried bool   `json:"cancelTried,omitempty"`
}

func VMStorageMoveReady() bool {
	return runtimeFile("/etc/systemd/system/"+storageMoveJobUnit+".service") == nil
}

func VMFileStorageMoveReady() bool {
	if !mountedVMDataReady() || !VMStorageMoveReady() {
		return false
	}
	unit, err := os.ReadFile("/etc/systemd/system/" + storageMoveJobUnit + ".service")
	return err == nil && strings.Contains(string(unit), "\nReadWritePaths=/etc/bbhyper/vms -/var/lib/private -/mnt/bbhyper-backup-volumes\n")
}

func DispatchVMStorageMove(ctx context.Context, operation string, input StorageMoveSpec) (StorageMoveStatus, error) {
	if !input.Valid(operation) {
		return StorageMoveStatus{}, ErrStorageMoveConflict
	}
	if !VMStorageMoveReady() || (input.UsesFileMove() && !VMFileStorageMoveReady()) {
		return StorageMoveStatus{}, ErrStorageMoveUnavailable
	}
	dir := filepath.Join(storageMoveJobs, operation)
	for _, path := range []string{storageMoveJobs, dir} {
		if !trustedImportDir(path) {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return StorageMoveStatus{}, err
			}
			if err := SyncDefinitions(filepath.Dir(path)); err != nil {
				return StorageMoveStatus{}, err
			}
			if !trustedImportDir(path) {
				return StorageMoveStatus{}, ErrStorageMoveConflict
			}
		}
	}
	var status StorageMoveStatus
	err := WithDefinitionLock(ctx, dir, true, func() error {
		var saved StorageMoveSpec
		switch err := readPrivateJobRecord(dir, "request.json", &saved); {
		case errors.Is(err, os.ErrNotExist) && input.Generation == 0:
			if input.Cancel {
				err = requestLiveStorageCancellation(ctx, dir, DefinitionsDir, input, input, storageMoveRecord{})
			} else {
				err = writePrivateJobRecord(dir, "request.json", input)
			}
			if err != nil {
				return err
			}
			saved = input
		case err != nil:
			return err
		}
		if !saved.Valid(operation) || !saved.sameMove(input) || input.Generation < saved.Generation {
			return ErrStorageMoveConflict
		}
		record, err := readStorageMoveRecord(dir, saved)
		if err != nil {
			return err
		}
		if input.Cancel && !saved.Cancel {
			if err := requestLiveStorageCancellation(ctx, dir, DefinitionsDir, input, saved, record); err != nil {
				return err
			}
		} else if input.Generation > saved.Generation {
			if input.Generation-saved.Generation != 1 || record.State != "paused" || record.Generation != saved.Generation {
				return ErrStorageMoveConflict
			}
			input.Cancel = saved.Cancel
			if err := savePrivateJobRecord(dir, "request.json", input, true); err != nil {
				return err
			}
		} else if record.matchesRun(saved) {
			status = record.StorageMoveStatus
			return nil
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", storageMoveJobUnit+operation+".service")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("queue VM storage move: %w: %s", err, output)
		}
		status = StorageMoveStatus{State: "pending"}
		return nil
	})
	return status, err
}

func (record storageMoveRecord) matchesRun(input StorageMoveSpec) bool {
	return record.State != "" && record.Generation == input.Generation &&
		(!input.Cancel || record.State != "paused" || record.CancelTried)
}

func readStorageMoveRecord(dir string, input StorageMoveSpec) (storageMoveRecord, error) {
	var record storageMoveRecord
	err := readPrivateJobRecord(dir, "result.json", &record)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return storageMoveRecord{}, nil
	case err != nil:
		return storageMoveRecord{}, err
	case !record.Valid(input) || record.State == "pending" || record.Generation > input.Generation ||
		(record.Generation != input.Generation && record.State != "paused"):
		return storageMoveRecord{}, ErrStorageMoveConflict
	default:
		return record, nil
	}
}

func RunVMStorageMoveJob(ctx context.Context, operation string) error {
	dir := filepath.Join(storageMoveJobs, operation)
	if !ValidID(operation) || !trustedImportDir(storageMoveJobs) || !trustedImportDir(dir) {
		return ErrStorageMoveUnavailable
	}
	// Serialize native transfers on the host. Their request and status remain
	// available under each job's lock while a disk is being copied.
	return WithDefinitionLock(ctx, storageMoveJobs, true, func() error {
		var input StorageMoveSpec
		var prior storageMoveRecord
		if err := WithDefinitionLock(ctx, dir, false, func() error {
			if err := readPrivateJobRecord(dir, "request.json", &input); err != nil {
				return err
			}
			if !input.Valid(operation) {
				return ErrStorageMoveConflict
			}
			var err error
			prior, err = readStorageMoveRecord(dir, input)
			return err
		}); err != nil {
			return err
		}
		if prior.matchesRun(input) {
			return nil
		}
		if input.UsesFileMove() {
			receipt, err := runLocalDiskMove(ctx, dir, DefinitionsDir, input)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			status := fileDiskMoveStatus(input, receipt, err)
			return writeStorageMoveResult(ctx, dir, input, status, err)
		}
		var moved Definition
		var err error
		if input.Live {
			moved, err = runLiveStorageMove(ctx, dir, input)
		} else {
			moved, err = MoveStoppedVMStorage(ctx, DefinitionsDir, input.VMID, input.StorageMoveInput)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var status StorageMoveStatus
		if err != nil {
			status = storageMoveFailure(err)
			if status.State == "failed" && input.Live {
				if _, recoveryErr := readLiveStorageMove(DefinitionsDir, input.VMID, input.StorageMoveInput); recoveryErr == nil {
					fmt.Fprintln(os.Stderr, err)
					status = StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
				}
			}
		} else {
			released, err := releaseVMStorageSource(ctx, DefinitionsDir, input.VMID, moved.StorageMove)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil {
				status = StorageMoveStatus{State: "completed", Move: released}
			} else {
				fmt.Fprintln(os.Stderr, err)
				code := "vm_storage_move_release_unconfirmed"
				if errors.Is(err, storage.ErrVMVolumeDependents) {
					code = "vm_storage_move_source_in_use"
				}
				status = StorageMoveStatus{State: "paused", Move: moved.StorageMove, ErrorCode: code}
			}
		}
		return writeStorageMoveResult(ctx, dir, input, status, err)
	})
}

func writeStorageMoveResult(ctx context.Context, dir string, input StorageMoveSpec, status StorageMoveStatus, err error) error {
	if !status.Valid(input) {
		return ErrStorageMoveConflict
	}
	result := storageMoveRecord{StorageMoveStatus: status, Generation: input.Generation,
		CancelTried: input.Cancel || errors.Is(err, errLiveStorageMoveCanceled) || errors.Is(err, errLiveStorageMoveCancelUnconfirmed)}
	return WithDefinitionLock(ctx, dir, true, func() error {
		return savePrivateJobRecord(dir, "result.json", result, true)
	})
}

func fileDiskMoveStatus(input StorageMoveSpec, receipt StorageMoveReceipt, err error) StorageMoveStatus {
	if err == nil {
		return StorageMoveStatus{State: "completed", Move: receipt}
	}
	fmt.Fprintln(os.Stderr, err)
	if receipt != (StorageMoveReceipt{}) {
		if receipt.SourceReleased {
			return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
		}
		code := "vm_storage_move_release_unconfirmed"
		if errors.Is(err, storage.ErrVMVolumeDependents) {
			code = "vm_storage_move_source_in_use"
		}
		return StorageMoveStatus{State: "paused", ErrorCode: code, Move: receipt}
	}
	status := storageMoveFailure(err)
	if status.State == "failed" {
		if _, journalErr := readLocalMove(DefinitionsDir, input); journalErr == nil {
			return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
		}
	}
	return status
}

func storageMoveFailure(err error) StorageMoveStatus {
	switch {
	case errors.Is(err, errLiveStorageMoveCanceled):
		return StorageMoveStatus{State: "canceled"}
	case errors.Is(err, errLiveStorageMoveCancelUnconfirmed):
		fmt.Fprintln(os.Stderr, err)
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
	case errors.Is(err, storage.ErrVMVolumeCapacity), errors.Is(err, ErrDiskCapacity):
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_disk_capacity"}
	case errors.Is(err, storage.ErrVMStoragePolicyMismatch):
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_policy_mismatch"}
	case errors.Is(err, storage.ErrZFSUnavailable), errors.Is(err, storage.ErrZFSUnconfirmed):
		fmt.Fprintln(os.Stderr, err)
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
	case errors.Is(err, ErrStorageMoveActive):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_active"}
	case errors.Is(err, ErrLiveStorageMoveInactive):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_live_inactive"}
	case errors.Is(err, ErrLiveStorageMoveStopped):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_live_guest_stopped"}
	case errors.Is(err, ErrVMStorageMoveInProgress):
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}
	case errors.Is(err, ErrVMOwnership):
		return StorageMoveStatus{State: "paused", ErrorCode: "vm_ownership_unconfirmed"}
	case errors.Is(err, ErrStorageMoveConflict), errors.Is(err, storage.ErrVMVolumeChanged):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_conflict"}
	case errors.Is(err, errMixedMoveSnapshots):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_format_snapshots"}
	case errors.Is(err, errMixedMoveAlignment):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_volume_alignment"}
	case errors.Is(err, errFileMoveSnapshots):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_live_snapshots"}
	case errors.Is(err, ErrStorageMoveUnsupported):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_unsupported"}
	case errors.Is(err, storage.ErrVMVolumeCopyVerification):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_verification"}
	case errors.Is(err, os.ErrNotExist):
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_not_found"}
	default:
		fmt.Fprintln(os.Stderr, err)
		return StorageMoveStatus{State: "failed", ErrorCode: "vm_storage_move_failed"}
	}
}
