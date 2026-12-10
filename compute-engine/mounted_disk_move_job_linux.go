package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

var errFileMoveSnapshots = errors.New("stop the VM to move a disk with internal snapshots")
var errMixedMoveSnapshots = errors.New("cross-format disk moves would lose snapshots")
var errMixedMoveAlignment = errors.New("the disk capacity is not aligned to the OpenZFS volume block size")

// File moves share the VM fence and worker queue with zvol moves. The journal
// remains until both the new assignment and source release are durable.
type localMoveJournal struct {
	Receipt                  StorageMoveReceipt
	Source, Target           localMoveDisk
	SourceStamp, TargetStamp moveDiskStamp
	Mirror                   systemDiskMirror `json:",omitzero"`
	Switching                bool             `json:",omitempty"`
}

func readLocalMove(definitions string, input StorageMoveSpec) (localMoveJournal, error) {
	var move localMoveJournal
	if err := readPrivateJobRecord(definitions, liveMoveName(input.VMID), &move); err != nil {
		return move, err
	}
	expected := move.Receipt.FileMove
	hasMirror := move.Mirror != (systemDiskMirror{})
	if move.Receipt.OperationID != input.OperationID || move.Receipt.PreviousRevision != input.Revision ||
		move.Source.Store != expected.SourceStorageID || move.Target.Store != expected.DestinationStorageID ||
		move.Target.Store != input.DestinationStorageID || move.Source.Volume != move.Receipt.Source ||
		move.Target.Volume != move.Receipt.Destination || input.Live != expected.Live ||
		move.Source.Data.ID != input.DataDiskID || expected.DataDiskID != input.DataDiskID ||
		move.Receipt.SourceReleased || move.Source.Volume.Valid() == (move.SourceStamp.Inode != 0) ||
		(hasMirror && (!input.Live || move.Mirror.Job != input.OperationID || move.Mirror.DataDisk != move.Source.Data)) ||
		(move.Switching && (!hasMirror || !move.targetReady())) {
		return localMoveJournal{}, ErrStorageMoveConflict
	}
	if input.FileSource {
		if move.Source.Volume.Valid() || move.Target.Store != "" || move.Target.Data != (VMDataDisk{}) ||
			move.TargetStamp.Inode != 0 || (hasMirror && !move.Target.Volume.Valid()) {
			return localMoveJournal{}, ErrStorageMoveConflict
		}
		if move.Target.Volume == (storage.VMVolumeRef{}) {
			return move, nil
		}
	} else if move.Target != localMoveDestination(move.Source, input.VMID, move.Target.Store, input.OperationID) {
		return localMoveJournal{}, ErrStorageMoveConflict
	}
	if !(StorageMoveStatus{Move: move.Receipt}).matchesMove(input) {
		return localMoveJournal{}, ErrStorageMoveConflict
	}
	return move, nil
}

func saveLocalMove(definitions, id string, move localMoveJournal) error {
	return savePrivateJobRecord(definitions, liveMoveName(id), move, true)
}

func selectedLocalMoveDisk(vm Definition, input StorageMoveSpec) (localMoveDisk, error) {
	if input.DataDiskID == "" {
		if vm.Clustered() || (input.FileSource && vm.ZFSVolume.Valid()) {
			return localMoveDisk{}, ErrStorageMoveUnsupported
		}
		if vm.ZFSVolume.Valid() && (vm.StoragePolicy.Valid() ||
			vm.StorageMove.OperationID != "" && !vm.StorageMove.SourceReleased) {
			return localMoveDisk{}, storage.ErrVMStoragePolicyMismatch
		}
		if input.FileSource && !storage.ValidVMVolumeSize(vm.SystemDiskBytes()) {
			return localMoveDisk{}, errMixedMoveAlignment
		}
		return localMoveDisk{Store: vm.SystemDiskStorageID, Volume: vm.ZFSVolume}, nil
	}
	for _, disk := range vm.DataDisks {
		if disk.ID == input.DataDiskID && (!disk.Disconnected || !input.Live) {
			return localMoveDisk{Store: disk.StorageID, Data: disk}, nil
		}
	}
	return localMoveDisk{}, ErrStorageMoveUnsupported
}

func prepareLocalMove(ctx context.Context, definitions string, input StorageMoveSpec) (Definition, localMoveJournal, error) {
	var vm Definition
	var move localMoveJournal
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		var err error
		vm, err = Load(definitions, input.VMID)
		if err != nil {
			return err
		}
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		move, err = readLocalMove(definitions, input)
		if err == nil {
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if vm.FileStorageMove.OperationID == input.OperationID {
			if !(StorageMoveStatus{Move: vm.FileStorageMove}).matchesMove(input) ||
				!vm.FileStorageMove.SourceReleased {
				return ErrStorageMoveConflict
			}
			return SyncDefinitions(definitions)
		}
		if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
			return err
		}
		if vm.FileStorageMove.OperationID != "" && !vm.FileStorageMove.SourceReleased {
			return ErrStorageMoveConflict
		}
		retired, err := DefinitionRetired(definitions, vm.ID)
		if err != nil || retired || vm.Revision() != input.Revision {
			return errors.Join(ErrStorageMoveConflict, err)
		}
		if err := checkLocalMovePower(ctx, input); err != nil {
			return err
		}
		source, err := selectedLocalMoveDisk(vm, input)
		if err != nil {
			return err
		}
		if !input.FileSource && source.Store == input.DestinationStorageID {
			return ErrStorageMoveConflict
		}
		stamp, err := prepareLocalMoveSource(ctx, vm, input, source)
		if err != nil {
			return err
		}
		target := localMoveDestination(source, vm.ID, input.DestinationStorageID, input.OperationID)
		move = localMoveJournal{Source: source, Target: target, SourceStamp: stamp, Receipt: StorageMoveReceipt{
			OperationID: input.OperationID, PreviousRevision: input.Revision, Source: source.Volume, FileMove: FileStorageMove{
				DataDiskID: input.DataDiskID, SourceStorageID: source.Store, DestinationStorageID: target.Store, Live: input.Live,
			},
		}}
		if input.Live && !input.FileSource {
			move.Mirror, err = planLiveLocalMove(ctx, vm, input, source, target)
			if err != nil {
				return err
			}
		}
		return writePrivateJobRecord(definitions, liveMoveName(vm.ID), move)
	})
	return vm, move, err
}

func prepareLocalMoveSource(ctx context.Context, vm Definition, input StorageMoveSpec, source localMoveDisk) (moveDiskStamp, error) {
	if source.Volume.Valid() {
		volume, err := storage.ReadVMVolume(ctx, vm.ID, source.Volume)
		if err != nil || volume.ReadOnly || volume.SizeBytes != vm.SystemDiskBytes() {
			return moveDiskStamp{}, errors.Join(ErrStorageMoveConflict, err)
		}
		snapshots, err := storage.ReadVMRecoverySnapshots(ctx, vm.ID, source.Volume)
		if len(snapshots) != 0 {
			return moveDiskStamp{}, errMixedMoveSnapshots
		}
		return moveDiskStamp{}, err
	}
	file, err := source.opened(ctx, vm, os.O_RDONLY)
	if err != nil {
		return moveDiskStamp{}, err
	}
	defer file.Close()
	if input.FileSource {
		if err := verifyNoConversionSnapshots(file); err != nil {
			return moveDiskStamp{}, err
		}
	}
	return stampMoveDisk(file)
}

func planLiveLocalMove(ctx context.Context, vm Definition, input StorageMoveSpec, source, target localMoveDisk) (systemDiskMirror, error) {
	socket := SocketPath(vm.ID)
	var plan systemDiskMirror
	var err error
	if source.Data != (VMDataDisk{}) {
		plan, err = dataDiskMirrorPlan(ctx, socket, input.OperationID, source.Data)
	} else {
		origin := mirrorDisk{Format: source.format()}
		switch {
		case source.Volume.Valid():
			origin.Volume = source.Volume.VolumeGUID
		case source.Store == "":
			origin.File = SystemDiskPath(vm.ID)
		default:
			origin.Volume = vm.systemDiskIdentity()
		}
		assignment := withMoveDisk(vm, target)
		destination := mirrorDisk{Volume: assignment.systemDiskIdentity(), Format: target.format()}
		if target.Volume.Valid() {
			destination.Volume = target.Volume.VolumeGUID
		}
		plan, err = planDiskMirror(ctx, socket, input.OperationID, VMDataDisk{}, origin, destination, zfsSystemDiskFDSet, mirrorSpareFDSet)
	}
	if err != nil {
		return plan, err
	}
	err = withMonitor(ctx, socket, func(m *qmp) error {
		if err := ensureNoBlockJobs(m); err != nil {
			return err
		}
		source, err := plan.attachedDisk(m)
		if err != nil {
			return err
		}
		if len(source.Image.Snapshots) != 0 {
			if input.FileSource {
				return errMixedMoveSnapshots
			}
			return errFileMoveSnapshots
		}
		return nil
	})
	return plan, err
}

func checkLocalMovePower(ctx context.Context, input StorageMoveSpec) error {
	power, err := PowerState(ctx, input.VMID)
	if err != nil {
		return err
	}
	if input.Live && power != "running" {
		return ErrLiveStorageMoveInactive
	}
	if !input.Live && power != "stopped" && power != "failed" {
		return ErrStorageMoveActive
	}
	return nil
}

func runLocalDiskMove(ctx context.Context, jobDir, definitions string, input StorageMoveSpec) (StorageMoveReceipt, error) {
	canceled, err := liveStorageCancelRequested(jobDir, input)
	if err != nil {
		return StorageMoveReceipt{}, err
	}
	if canceled {
		return StorageMoveReceipt{}, cancelLocalMove(ctx, definitions, input)
	}
	operation, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if input.Live {
		go watchLiveStorageCancellation(operation, stop, jobDir, input)
	}
	vm, move, err := prepareLocalMove(operation, definitions, input)
	if err == nil {
		switch {
		case vm.FileStorageMove.OperationID == input.OperationID:
			// A zvol has no file inode stamp. Only a missing journal
			// with a completed receipt can skip source cleanup.
			if move.Receipt.OperationID == "" {
				return vm.FileStorageMove, nil
			}
			return finishLocalMove(operation, definitions, vm, move)
		default:
			err = transferLocalMove(operation, jobDir, definitions, vm, input, move)
		}
	}
	if errors.Is(err, errLiveStorageMoveCanceled) || errors.Is(context.Cause(operation), errLiveStorageMoveCanceled) {
		return StorageMoveReceipt{}, cancelLocalMove(ctx, definitions, input)
	}
	if err != nil {
		return StorageMoveReceipt{}, err
	}
	vm, err = Load(definitions, input.VMID)
	if err != nil {
		return StorageMoveReceipt{}, err
	}
	move, err = readLocalMove(definitions, input)
	if err != nil {
		return StorageMoveReceipt{}, err
	}
	return finishLocalMove(operation, definitions, vm, move)
}

func transferLocalMove(ctx context.Context, jobDir, definitions string, vm Definition, input StorageMoveSpec, move localMoveJournal) error {
	power, err := PowerState(ctx, vm.ID)
	if err != nil {
		return err
	}
	if input.Live && (power == "stopped" || power == "failed") {
		if err := discardLocalMove(ctx, definitions, vm, input, move); err != nil {
			return err
		}
		return ErrLiveStorageMoveStopped
	}
	if vm.Revision() != input.Revision {
		return ErrStorageMoveConflict
	}
	if !move.targetReady() || (input.Live && move.Mirror == (systemDiskMirror{})) {
		if err := move.provisionTarget(ctx, definitions, vm, input); err != nil {
			return err
		}
	}

	if input.Live {
		if err := runLocalMirror(ctx, jobDir, definitions, vm, input, move); err != nil {
			return err
		}
	} else {
		if power != "stopped" && power != "failed" {
			return ErrStorageMoveActive
		}
		if err := copyOfflineMove(ctx, vm, move, input.OperationID); err != nil {
			return err
		}
	}
	return commitLocalMove(ctx, definitions, vm, input, move)
}

func (move localMoveJournal) targetReady() bool {
	return move.Target.Volume.Valid() || move.TargetStamp.Inode != 0
}

func (move *localMoveJournal) provisionTarget(ctx context.Context, definitions string, vm Definition, input StorageMoveSpec) error {
	if input.FileSource && !move.Target.Volume.Valid() {
		volume, err := storage.CreateMixedMoveVolume(ctx, vm.ID, input.DestinationPoolGUID, vm.SystemDiskBytes(),
			mixedMoveIdentity(vm.ID, input.OperationID), input.Requirements.VMStorageConstraints)
		if err != nil {
			return err
		}
		move.Target.Volume, move.Receipt.Destination = volume.Ref, volume.Ref
		if err := saveLocalMove(definitions, vm.ID, *move); err != nil {
			return err
		}
	}
	if !input.FileSource && !move.targetReady() {
		if err := move.Target.provision(ctx, vm, input.OperationID); err != nil {
			return err
		}
		file, err := move.Target.openedTarget(ctx, vm, input.OperationID)
		if err != nil {
			return err
		}
		move.TargetStamp, err = stampMoveDisk(file)
		file.Close()
		if err != nil || move.TargetStamp == move.SourceStamp {
			return errors.Join(ErrStorageMoveConflict, err)
		}
	}
	if input.Live && move.Mirror == (systemDiskMirror{}) {
		plan, err := planLiveLocalMove(ctx, vm, input, move.Source, move.Target)
		if err != nil {
			return err
		}
		move.Mirror = plan
	}
	return saveLocalMove(definitions, vm.ID, *move)
}

func copyOfflineMove(ctx context.Context, vm Definition, move localMoveJournal, operation string) error {
	source, err := move.Source.opened(ctx, vm, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := move.Source.verify(source, move.SourceStamp, vm.SystemDiskBytes(), false); err != nil {
		return err
	}
	target, err := move.openTarget(ctx, vm, operation, false)
	if err != nil {
		return err
	}
	defer target.Close()
	if move.Source.Volume.Valid() || move.Target.Volume.Valid() {
		return copyMixedDisk(ctx, source, target, move.Source.format(), move.Target.format())
	}
	return copyStoppedLocalDisk(ctx, source, target, vm.ID, move.Source.Data.ID)
}

func verifyMoveDiskStamp(file *os.File, expected moveDiskStamp) error {
	stamp, err := stampMoveDisk(file)
	if err != nil || stamp != expected {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	return nil
}

func runLocalMirror(ctx context.Context, jobDir, definitions string, vm Definition, input StorageMoveSpec, move localMoveJournal) error {
	socket := SocketPath(vm.ID)
	if !move.Switching {
		source, err := move.Source.opened(ctx, vm, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer source.Close()
		if err := move.Source.verify(source, move.SourceStamp, vm.SystemDiskBytes(), false); err != nil {
			return err
		}
		openTarget := func() (*os.File, error) {
			return move.openTarget(ctx, vm, input.OperationID, true)
		}
		if err := move.Mirror.startTransfer(ctx, socket, move.Target.fileDriver(), true, 0, openTarget); err != nil {
			return err
		}
		if err := move.Mirror.waitTransferReady(ctx, socket); err != nil {
			return err
		}
		if move.Target.Volume.Valid() {
			if err := storage.CheckVMVolumeStoragePolicy(ctx, vm.ID, move.Target.Volume, vm.SystemDiskBytes(),
				input.Requirements.VMStorageConstraints); err != nil {
				return err
			}
		}
		if err := WithDefinitionLock(ctx, jobDir, true, func() error {
			canceled, err := liveStorageCancelRequested(jobDir, input)
			if err != nil {
				return err
			}
			if canceled {
				return errLiveStorageMoveCanceled
			}
			move.Switching = true
			return saveLocalMove(definitions, vm.ID, move)
		}); err != nil {
			return err
		}
	}
	pivot, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := pauseLiveStorageGuest(pivot, socket); err != nil {
		return err
	}
	if err := move.Mirror.pivotPaused(pivot, socket); err != nil {
		return err
	}
	if !move.Source.Volume.Valid() && !move.Target.Volume.Valid() {
		if err := move.carryLiveBackupCheckpoint(pivot, socket, vm); err != nil {
			fmt.Fprintln(os.Stderr, "could not carry the backup checkpoint through live storage move:", err)
		}
	}
	return nil
}

func commitLocalMove(ctx context.Context, definitions string, vm Definition, input StorageMoveSpec, move localMoveJournal) error {
	return WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := Load(definitions, vm.ID)
		if err != nil || current.Revision() != input.Revision {
			return errors.Join(ErrStorageMoveConflict, err)
		}
		if err := CheckVMOwnership(ctx, current); err != nil {
			return err
		}
		// The target is pinned to the same inode prepared for this operation.
		file, err := move.Target.openedTarget(ctx, vm, input.OperationID)
		if err != nil {
			return err
		}
		defer file.Close()
		if err := move.Target.verify(file, move.TargetStamp, vm.SystemDiskBytes(), true); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return err
		}
		if move.Target.Volume.Valid() {
			if err := storage.CheckVMVolumeStoragePolicy(ctx, vm.ID, move.Target.Volume, vm.SystemDiskBytes(),
				input.Requirements.VMStorageConstraints); err != nil {
				return err
			}
		}
		current = withMoveDisk(current, move.Target)
		current.FileStorageMove = move.Receipt
		return CommitEdit(definitions, current)
	})
}

func finishLocalMove(ctx context.Context, definitions string, vm Definition, move localMoveJournal) (StorageMoveReceipt, error) {
	receipt := move.Receipt
	if vm.FileStorageMove.SourceReleased {
		receipt.SourceReleased = true
		if vm.FileStorageMove != receipt {
			return StorageMoveReceipt{}, ErrStorageMoveConflict
		}
		return receipt, clearLiveStorageMove(definitions, vm.ID)
	}
	if vm.FileStorageMove != receipt || !receipt.matchesFileDefinition(vm) {
		return StorageMoveReceipt{}, ErrStorageMoveConflict
	}
	if receipt.FileMove.Live {
		if err := finishLocalMirror(ctx, vm.ID, move.Mirror); err != nil {
			return receipt, err
		}
	}
	if err := move.Source.retire(ctx, vm, move.SourceStamp); err != nil {
		return receipt, err
	}
	receipt.SourceReleased = true
	err := WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := Load(definitions, vm.ID)
		if err != nil || current.FileStorageMove != move.Receipt {
			return errors.Join(ErrStorageMoveConflict, err)
		}
		current.FileStorageMove = receipt
		return CommitEdit(definitions, current)
	})
	if err != nil {
		return move.Receipt, err
	}
	return receipt, clearLiveStorageMove(definitions, vm.ID)
}

func finishLocalMirror(ctx context.Context, vmID string, mirror systemDiskMirror) error {
	state, err := PowerState(ctx, vmID)
	if err != nil {
		return err
	}
	switch state {
	case "stopped", "failed":
		return nil
	case "running", "paused":
		socket := SocketPath(vmID)
		if err := mirror.finishTransfer(ctx, socket); err != nil {
			return err
		}
		if state == "paused" {
			if err := Apply(ctx, socket, "resume"); err != nil {
				return err
			}
			observed, err := State(ctx, socket)
			if err != nil || !observed.Running {
				return errors.Join(errDiskMirrorUnconfirmed, err)
			}
		}
		return nil
	default:
		return errDiskMirrorUnconfirmed
	}
}

func cancelLocalMove(ctx context.Context, definitions string, input StorageMoveSpec) error {
	vm, err := Load(definitions, input.VMID)
	if err != nil {
		return errors.Join(errLiveStorageMoveCancelUnconfirmed, err)
	}
	move, err := readLocalMove(definitions, input)
	if vm.FileStorageMove.OperationID == input.OperationID || move.Switching {
		return ErrLiveStorageMoveCommitted
	}
	if errors.Is(err, os.ErrNotExist) {
		return errLiveStorageMoveCanceled
	}
	if err != nil {
		return errors.Join(errLiveStorageMoveCancelUnconfirmed, err)
	}
	state, err := PowerState(ctx, vm.ID)
	if err != nil {
		return errors.Join(errLiveStorageMoveCancelUnconfirmed, err)
	}
	switch state {
	case "stopped", "failed":
	case "running", "paused":
		if move.Mirror != (systemDiskMirror{}) {
			if err := move.Mirror.cancelTransfer(ctx, SocketPath(vm.ID)); err != nil {
				return errors.Join(errLiveStorageMoveCancelUnconfirmed, err)
			}
		}
	default:
		return errLiveStorageMoveCancelUnconfirmed
	}
	if err := discardLocalMove(ctx, definitions, vm, input, move); err != nil {
		return errors.Join(errLiveStorageMoveCancelUnconfirmed, err)
	}
	return errLiveStorageMoveCanceled
}

func discardLocalMove(ctx context.Context, definitions string, vm Definition, input StorageMoveSpec, move localMoveJournal) error {
	if vm.Revision() != input.Revision || vm.FileStorageMove.OperationID == input.OperationID {
		return ErrStorageMoveConflict
	}
	if input.FileSource {
		volume, err := storage.ReadMixedMoveVolume(ctx, vm.ID, input.DestinationPoolGUID, mixedMoveIdentity(vm.ID, input.OperationID))
		if errors.Is(err, storage.ErrVMVolumeNotFound) {
			return clearLiveStorageMove(definitions, vm.ID)
		}
		if err != nil || volume.SizeBytes != vm.SystemDiskBytes() || (move.Target.Volume.Valid() && move.Target.Volume != volume.Ref) {
			return errors.Join(ErrStorageMoveConflict, err)
		}
		if err := storage.DestroyVMVolume(ctx, vm.ID, volume.Ref); err != nil {
			return err
		}
		return clearLiveStorageMove(definitions, vm.ID)
	}
	disk, err := move.Target.openedTarget(ctx, vm, input.OperationID)
	if errors.Is(err, os.ErrNotExist) && !errors.Is(err, backup.ErrLocalBackupStorage) {
		// The datastore was verified and the provisional disk is absent.
		return clearLiveStorageMove(definitions, vm.ID)
	}
	if err != nil {
		return err
	}
	stamp, err := stampMoveDisk(disk)
	disk.Close()
	if err != nil || (move.TargetStamp.Inode != 0 && stamp != move.TargetStamp) {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	if err := move.Target.retire(ctx, vm, stamp); err != nil {
		return err
	}
	return clearLiveStorageMove(definitions, vm.ID)
}
