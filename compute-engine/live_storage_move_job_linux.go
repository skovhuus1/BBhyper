//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

var errLiveStorageMoveCanceled = errors.New("the live system disk move was canceled")
var errLiveStorageMoveCancelUnconfirmed = errors.New("the canceled live system disk move could not be verified")

// The dispatcher and the worker both hold the job lock when deciding between
// canceling and starting cutover. The decision survives a restart of either.
func requestLiveStorageCancellation(ctx context.Context, jobDir, definitions string, input, saved StorageMoveSpec, record storageMoveRecord) error {
	if record.Generation == saved.Generation && record.State != "" {
		if record.State == "completed" {
			return ErrLiveStorageMoveCommitted
		}
		if record.State != "paused" || input.Generation-saved.Generation > 1 {
			return ErrStorageMoveConflict
		}
	} else if input.Generation != saved.Generation {
		return ErrStorageMoveConflict
	}
	if err := verifyStorageMoveCancelable(definitions, input); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return savePrivateJobRecord(jobDir, "request.json", input, true)
}

func verifyStorageMoveCancelable(definitions string, input StorageMoveSpec) error {
	vm, err := Load(definitions, input.VMID)
	if err != nil {
		return err
	}
	var switching bool
	var receipt StorageMoveReceipt
	if input.UsesFileMove() {
		move, err := readLocalMove(definitions, input)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		switching, receipt = move.Switching, vm.FileStorageMove
	} else {
		move, err := readLiveStorageMove(definitions, input.VMID, input.StorageMoveInput)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		switching, receipt = move.Switching, vm.StorageMove
	}
	if switching || receipt.OperationID == input.OperationID {
		return ErrLiveStorageMoveCommitted
	}
	return nil
}

func runLiveStorageMove(ctx context.Context, jobDir string, input StorageMoveSpec) (Definition, error) {
	canceled, err := liveStorageCancelRequested(jobDir, input)
	if err != nil {
		return Definition{}, err
	}
	if canceled {
		return Definition{}, cancelLiveStorageMove(ctx, DefinitionsDir, input)
	}
	operation, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go watchLiveStorageCancellation(operation, stop, jobDir, input)
	markSwitching := func(move liveStorageMove) error {
		return beginLiveStorageCutover(operation, jobDir, DefinitionsDir, input, move)
	}
	moved, err := moveLiveVMStorage(operation, DefinitionsDir, input.VMID, input.StorageMoveInput, markSwitching)
	if errors.Is(err, errLiveStorageMoveCanceled) || errors.Is(context.Cause(operation), errLiveStorageMoveCanceled) {
		return Definition{}, cancelLiveStorageMove(ctx, DefinitionsDir, input)
	}
	return moved, err
}

func beginLiveStorageCutover(ctx context.Context, jobDir, definitions string, input StorageMoveSpec, move liveStorageMove) error {
	return WithDefinitionLock(ctx, jobDir, true, func() error {
		canceled, err := liveStorageCancelRequested(jobDir, input)
		if err != nil {
			return err
		}
		if canceled {
			return errLiveStorageMoveCanceled
		}
		return writeLiveStorageMove(definitions, input.VMID, move)
	})
}

func liveStorageCancelRequested(jobDir string, input StorageMoveSpec) (bool, error) {
	var saved StorageMoveSpec
	if err := readPrivateJobRecord(jobDir, "request.json", &saved); err != nil {
		return false, err
	}
	if !saved.Valid(input.OperationID) || !saved.sameMove(input) || saved.Generation != input.Generation {
		return false, ErrStorageMoveConflict
	}
	return saved.Cancel, nil
}

func watchLiveStorageCancellation(ctx context.Context, stop context.CancelCauseFunc, jobDir string, input StorageMoveSpec) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if canceled, err := liveStorageCancelRequested(jobDir, input); err != nil {
				stop(err)
				return
			} else if canceled {
				stop(errLiveStorageMoveCanceled)
				return
			}
		}
	}
}

func cancelLiveStorageMove(ctx context.Context, definitions string, input StorageMoveSpec) error {
	if err := cleanupCanceledLiveStorageMove(ctx, definitions, input); err != nil {
		return fmt.Errorf("%w: %w", errLiveStorageMoveCancelUnconfirmed, err)
	}
	return errLiveStorageMoveCanceled
}

func cleanupCanceledLiveStorageMove(ctx context.Context, definitions string, input StorageMoveSpec) error {
	vm, err := Load(definitions, input.VMID)
	if err != nil {
		return err
	}
	move, err := readLiveStorageMove(definitions, input.VMID, input.StorageMoveInput)
	if vm.StorageMove.OperationID == input.OperationID || move.Switching {
		return ErrLiveStorageMoveCommitted
	}
	if errors.Is(err, os.ErrNotExist) {
		return SyncDefinitions(definitions)
	}
	if err != nil {
		return err
	}
	if move.Mirror != (systemDiskMirror{}) {
		state, err := PowerState(ctx, input.VMID)
		if err != nil {
			return err
		}
		switch state {
		case "running", "paused":
			if err := move.Mirror.cancelTransfer(ctx, SocketPath(input.VMID)); err != nil {
				return err
			}
		case "stopped", "failed":
			// An inactive unit has released every QEMU descriptor.
		default:
			return errDiskMirrorUnconfirmed
		}
	}
	return discardUncommittedLiveMove(ctx, definitions, vm, input.StorageMoveInput, move, false)
}
