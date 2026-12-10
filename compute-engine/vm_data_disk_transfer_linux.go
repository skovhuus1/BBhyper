//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	activeDataDiskTransfers  = ".pending-data-disk-transfers"
	dataDiskTransferReceipts = ".data-disk-transfer-receipts"
)

type dataDiskTransferRecord struct {
	Spec           VMDataDiskTransferSpec
	Source, Target VMDataDisk
	Stamp          moveDiskStamp
	SourceAfter    string
	TargetAfter    string
}

func ensureDataDiskTransferIdle(definitions, vmID string) error {
	return checkDataDiskTransferJournal(definitions, vmID, "")
}

func checkDataDiskTransferJournal(definitions, vmID, operationID string) error {
	pending := filepath.Join(definitions, activeDataDiskTransfers)
	entries, err := os.ReadDir(pending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		parts := strings.Split(entry.Name(), ".")
		if len(parts) != 4 || parts[3] != "json" || !ValidID(parts[0]) || !ValidID(parts[1]) || !ValidID(parts[2]) {
			continue
		}
		if parts[0] == vmID || parts[1] == vmID || parts[2] == operationID {
			return ErrVMStorageMoveInProgress
		}
	}
	return nil
}

func (spec VMDataDiskTransferSpec) pendingName() string {
	return spec.SourceVMID + "." + spec.TargetVMID + "." + spec.OperationID + ".json"
}

// TransferVMDataDisk moves the original image on a single host. The caller
// holds the definition lock shared with VM start, storage and other edits.
func TransferVMDataDisk(ctx context.Context, definitions string, spec VMDataDiskTransferSpec,
	stateOf func(context.Context, string) (string, error),
) (string, error) {
	return transferVMDataDisk(ctx, definitions, "/var/lib", spec, stateOf)
}

func transferVMDataDisk(ctx context.Context, definitions, stateRoot string, spec VMDataDiskTransferSpec,
	stateOf func(context.Context, string) (string, error),
) (string, error) {
	if !spec.valid() {
		return "", ErrVMDataDiskTransferConflict
	}
	pending := filepath.Join(definitions, activeDataDiskTransfers)
	receipts := filepath.Join(definitions, dataDiskTransferReceipts)
	receipt := spec.OperationID + ".json"
	var record dataDiskTransferRecord
	if err := readPrivateJobRecord(receipts, receipt, &record); err == nil {
		if !record.matches(spec) {
			return "", ErrVMDataDiskTransferConflict
		}
		return record.TargetAfter, errors.Join(SyncDefinitions(receipts), SyncDefinitions(pending))
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	err := readPrivateJobRecord(pending, spec.pendingName(), &record)
	resuming := err == nil
	if resuming && !record.matches(spec) {
		return "", ErrVMDataDiskTransferConflict
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	source, target, err := stoppedDataDiskTransferVMs(ctx, definitions, spec, stateOf)
	if err != nil {
		if resuming {
			err = errors.Join(ErrVMDataDiskTransferPending, err)
		}
		return "", err
	}
	if !resuming {
		if err := checkDataDiskTransferJournal(definitions, spec.SourceVMID, spec.OperationID); err != nil {
			return "", err
		}
		for _, machine := range []Definition{source, target} {
			if err := EnsureVMStorageMoveIdle(definitions, machine.ID); err != nil {
				return "", err
			}
		}
		record, err = planDataDiskTransfer(source, target, spec)
		if err != nil {
			return "", err
		}
	}
	from, to, err := openDataDiskTransferDirectories(ctx, stateRoot, record, resuming)
	if err != nil {
		if resuming {
			return "", errors.Join(ErrVMDataDiskTransferPending, err)
		}
		return "", errors.Join(ErrVMDataDiskUnavailable, err)
	}
	defer from.close()
	defer to.close()
	if !resuming {
		record.Stamp, err = verifyDataDiskTransferSource(record, from, to)
		if err != nil {
			return "", errors.Join(err, to.removeEmptyMountedDirectory())
		}
		for _, dir := range []string{pending, receipts} {
			if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			if err := requirePrivateVMStateRoot(dir); err != nil {
				return "", err
			}
		}
		if err := SyncDefinitions(definitions); err != nil {
			return "", err
		}
		if err := writePrivateJobRecord(pending, spec.pendingName(), record); err != nil {
			return "", errors.Join(ErrVMDataDiskTransferPending, err)
		}
	}
	if err := SyncDefinitions(pending); err != nil {
		return "", errors.Join(ErrVMDataDiskTransferPending, err)
	}
	if err := finishDataDiskTransfer(definitions, record, source, target, from, to); err != nil {
		return "", errors.Join(ErrVMDataDiskTransferPending, err)
	}
	if err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(pending, spec.pendingName()), unix.AT_FDCWD,
		filepath.Join(receipts, receipt), unix.RENAME_NOREPLACE); err != nil {
		return "", errors.Join(ErrVMDataDiskTransferPending, err)
	}
	if err := errors.Join(SyncDefinitions(receipts), SyncDefinitions(pending)); err != nil {
		return "", errors.Join(ErrVMDataDiskTransferPending, err)
	}
	return record.TargetAfter, nil
}

func stoppedDataDiskTransferVMs(ctx context.Context, definitions string, spec VMDataDiskTransferSpec,
	stateOf func(context.Context, string) (string, error),
) (source, target Definition, err error) {
	for _, item := range []struct {
		id string
		vm *Definition
	}{{spec.SourceVMID, &source}, {spec.TargetVMID, &target}} {
		retired, err := DefinitionRetired(definitions, item.id)
		if err != nil || retired {
			return source, target, errors.Join(ErrVMDataDiskTransferConflict, err)
		}
		*item.vm, err = Load(definitions, item.id)
		if err != nil {
			return source, target, errors.Join(ErrVMDataDiskTransferConflict, err)
		}
		if item.vm.Clustered() || item.vm.UbuntuAutoinstall && item.vm.FinishedInstallation == (ISOAttachment{}) {
			return source, target, ErrVMDataDiskUnsupported
		}
		state, err := stateOf(ctx, item.id)
		if err != nil {
			return source, target, err
		}
		if state != "stopped" && state != "failed" {
			return source, target, ErrVMDataDiskInactive
		}
	}
	return source, target, nil
}

func planDataDiskTransfer(source, target Definition, spec VMDataDiskTransferSpec) (dataDiskTransferRecord, error) {
	if source.Revision() != spec.SourceRevision || target.Revision() != spec.TargetRevision {
		return dataDiskTransferRecord{}, ErrVMDataDiskTransferConflict
	}
	record := dataDiskTransferRecord{Spec: spec}
	for _, disk := range source.DataDisks {
		if disk.ID == spec.DiskID {
			record.Source = disk
			break
		}
	}
	if record.Source == (VMDataDisk{}) {
		return dataDiskTransferRecord{}, ErrVMDataDiskTransferConflict
	}
	if !record.Source.Disconnected {
		return dataDiskTransferRecord{}, ErrVMDataDiskTransferAttached
	}
	var free uint8
	for slot, disk := range target.DataDisks {
		if disk.ID == spec.DiskID {
			return dataDiskTransferRecord{}, ErrVMDataDiskTransferConflict
		}
		if free == 0 && disk == (VMDataDisk{}) {
			free = uint8(slot + 1)
		}
	}
	if free == 0 {
		return dataDiskTransferRecord{}, ErrVMDataDiskTransferSlots
	}
	record.Target = record.Source
	record.Target.Slot, record.Target.Disconnected = free, false
	record.Target.LastResizeID = ""
	if record.Target.StorageID != "" {
		record.Target.StorageGeneration = fmt.Sprintf("%x", sha256.Sum256([]byte("bbhyper-data-disk-transfer/v1/"+spec.TargetVMID+"/"+spec.OperationID)))
	}
	sourceAfter, err := releaseVMDataDisk(source, record.Source, record.Spec.OperationID)
	if err != nil {
		return dataDiskTransferRecord{}, err
	}
	targetAfter := record.assignDisk(target)
	if err := errors.Join(sourceAfter.Validate(), targetAfter.Validate()); err != nil {
		return dataDiskTransferRecord{}, err
	}
	record.SourceAfter, record.TargetAfter = sourceAfter.Revision(), targetAfter.Revision()
	return record, nil
}

func (record dataDiskTransferRecord) matches(spec VMDataDiskTransferSpec) bool {
	return record.Spec == spec && record.Stamp.Inode != 0 && record.Source.Valid() && record.Target.Valid() &&
		record.Source.ID == spec.DiskID && record.Target.ID == spec.DiskID &&
		record.Source.Disconnected && !record.Target.Disconnected && record.Source.StorageID == record.Target.StorageID &&
		record.Source.SizeGiB == record.Target.SizeGiB &&
		ValidMediaDigest(record.SourceAfter) && ValidMediaDigest(record.TargetAfter)
}

func (record dataDiskTransferRecord) assignDisk(vm Definition) Definition {
	vm.DataDisks[record.Target.Slot-1] = record.Target
	vm.DataDiskController = true
	vm.LastEditID = record.Spec.OperationID
	return vm
}

func finishDataDiskTransfer(definitions string, record dataDiskTransferRecord, source, target Definition,
	from, to managedDataDiskDirectory,
) error {
	sourceRevision, targetRevision := source.Revision(), target.Revision()
	if sourceRevision != record.Spec.SourceRevision && sourceRevision != record.SourceAfter ||
		targetRevision != record.Spec.TargetRevision && targetRevision != record.TargetAfter ||
		targetRevision == record.TargetAfter && sourceRevision != record.SourceAfter {
		return ErrVMDataDiskTransferConflict
	}
	afterSource, err := releaseVMDataDisk(source, record.Source, record.Spec.OperationID)
	if err != nil {
		return err
	}
	afterTarget := record.assignDisk(target)
	if afterSource.Revision() != record.SourceAfter || afterTarget.Revision() != record.TargetAfter {
		return ErrVMDataDiskTransferConflict
	}
	if err := moveDataDiskTransferImage(record, from, to); err != nil {
		return err
	}
	if sourceRevision != record.SourceAfter {
		if err := CommitEdit(definitions, afterSource); err != nil {
			return err
		}
	}
	if targetRevision != record.TargetAfter {
		if err := CommitEdit(definitions, afterTarget); err != nil {
			return err
		}
	}
	return from.removeEmptyMountedDirectory()
}
