//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const dataDiskRemovalReceipts = ".data-disk-removal-receipts"

type dataDiskRemovalRecord struct {
	Spec  VMDataDiskRemovalSpec
	Disk  VMDataDisk
	Stamp moveDiskStamp
	After string
}

func dataDiskRemovalName(id string) string { return ".data-disk-removal-" + id + ".json" }

func (record dataDiskRemovalRecord) stagedName() string {
	return ".removing-" + record.Spec.OperationID + "-" + record.Disk.fileName()
}

func ensureDataDiskRemovalIdle(definitions, vmID string) error {
	_, err := os.Lstat(filepath.Join(definitions, dataDiskRemovalName(vmID)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	default:
		return errors.Join(ErrDataDiskRemovalInProgress, ErrVMStorageMoveInProgress)
	}
}

// RemoveVMDataDisk removes one approved, disconnected image. The caller
// takes the definition lock shared with VM start and other storage changes.
func RemoveVMDataDisk(ctx context.Context, definitions string, spec VMDataDiskRemovalSpec,
	stateOf func(context.Context, string) (string, error),
) (string, error) {
	return removeVMDataDisk(ctx, definitions, "/var/lib", spec, stateOf)
}

func removeVMDataDisk(ctx context.Context, definitions, stateRoot string, spec VMDataDiskRemovalSpec,
	stateOf func(context.Context, string) (string, error),
) (_ string, err error) {
	if !spec.valid() {
		return "", ErrDataDiskRemovalConflict
	}
	receipts := filepath.Join(definitions, dataDiskRemovalReceipts)
	receipt := spec.OperationID + ".json"
	var record dataDiskRemovalRecord
	if err := readPrivateJobRecord(receipts, receipt, &record); err == nil {
		if !record.matches(spec) {
			return "", ErrDataDiskRemovalConflict
		}
		return record.After, errors.Join(SyncDefinitions(receipts), SyncDefinitions(definitions))
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	name := dataDiskRemovalName(spec.VMID)
	err = readPrivateJobRecord(definitions, name, &record)
	pending := err == nil
	if pending && !record.matches(spec) {
		return "", ErrDataDiskRemovalConflict
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	defer func() {
		if pending && err != nil {
			err = errors.Join(ErrDataDiskRemovalPending, err)
		}
	}()
	vm, err := stoppedDataDiskRemovalVM(ctx, definitions, spec, stateOf)
	if err != nil {
		return "", err
	}
	if !pending {
		if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
			return "", err
		}
		record, err = planDataDiskRemoval(vm, spec)
		if err != nil {
			return "", err
		}
	}
	location, err := openManagedDataDiskDirectory(ctx, stateRoot, vm.ID, record.Disk, false)
	if errors.Is(err, os.ErrNotExist) && pending && vm.Revision() == record.After && record.Disk.StorageID != "" {
		// Directory cleanup may have completed before the receipt became
		// durable. Verify absence on the original, still-mounted datastore.
		if err := confirmRemovedDataDiskDirectory(ctx, record); err != nil {
			return "", err
		}
	} else {
		if err != nil {
			return "", errors.Join(ErrVMDataDiskUnavailable, err)
		}
		defer location.close()
		if !pending {
			record.Stamp, err = inspectDataDiskForRemoval(ctx, location.directory, record.Disk)
			if err != nil {
				return "", err
			}
			if err := os.Mkdir(receipts, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			if err := requirePrivateVMStateRoot(receipts); err != nil {
				return "", err
			}
			pending = true
			if err := writePrivateJobRecord(definitions, name, record); err != nil {
				return "", err
			}
		}
		if err := SyncDefinitions(definitions); err != nil {
			return "", err
		}
		if err := finishDataDiskRemoval(definitions, vm, location, record); err != nil {
			return "", err
		}
	}
	if err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(definitions, name), unix.AT_FDCWD,
		filepath.Join(receipts, receipt), unix.RENAME_NOREPLACE); err != nil {
		return "", err
	}
	return record.After, errors.Join(SyncDefinitions(receipts), SyncDefinitions(definitions))
}

func stoppedDataDiskRemovalVM(ctx context.Context, definitions string, spec VMDataDiskRemovalSpec,
	stateOf func(context.Context, string) (string, error),
) (Definition, error) {
	retired, err := DefinitionRetired(definitions, spec.VMID)
	if err != nil || retired {
		return Definition{}, errors.Join(ErrDataDiskRemovalConflict, err)
	}
	vm, err := Load(definitions, spec.VMID)
	if err != nil {
		return Definition{}, errors.Join(ErrDataDiskRemovalConflict, err)
	}
	if vm.Clustered() {
		return Definition{}, ErrVMDataDiskUnsupported
	}
	state, err := stateOf(ctx, vm.ID)
	if err != nil {
		return Definition{}, err
	}
	if state != "stopped" && state != "failed" {
		return Definition{}, ErrDataDiskRemovalActive
	}
	return vm, nil
}

func planDataDiskRemoval(vm Definition, spec VMDataDiskRemovalSpec) (dataDiskRemovalRecord, error) {
	if vm.Revision() != spec.Revision || vm.Name != spec.ConfirmName {
		return dataDiskRemovalRecord{}, ErrDataDiskRemovalConflict
	}
	if vm.Protection.Delete {
		return dataDiskRemovalRecord{}, ErrDataDiskRemovalProtected
	}
	for _, disk := range vm.DataDisks {
		if disk.ID != spec.DiskID {
			continue
		}
		if !disk.Disconnected {
			return dataDiskRemovalRecord{}, ErrDataDiskRemovalConnected
		}
		after, err := releaseVMDataDisk(vm, disk, spec.OperationID)
		if err != nil {
			return dataDiskRemovalRecord{}, err
		}
		if err := after.Validate(); err != nil {
			return dataDiskRemovalRecord{}, err
		}
		return dataDiskRemovalRecord{Spec: spec, Disk: disk, After: after.Revision()}, nil
	}
	return dataDiskRemovalRecord{}, ErrDataDiskRemovalConflict
}

func (record dataDiskRemovalRecord) matches(spec VMDataDiskRemovalSpec) bool {
	return record.Spec == spec && record.Disk.Valid() && record.Disk.Disconnected &&
		record.Disk.ID == spec.DiskID && record.Stamp.Inode != 0 && ValidMediaDigest(record.After)
}

func inspectDataDiskForRemoval(ctx context.Context, directory *os.File, disk VMDataDisk) (moveDiskStamp, error) {
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(int(directory.Fd()), &filesystem); err != nil {
		return moveDiskStamp{}, err
	}
	if filesystem.Flags&unix.ST_RDONLY != 0 {
		return moveDiskStamp{}, ErrVMDataDiskUnavailable
	}
	file, err := openManagedDataDiskFile(directory, disk.fileName(), disk, os.O_RDONLY)
	if err != nil {
		return moveDiskStamp{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	defer file.Close()
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		return moveDiskStamp{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	source := openDiskImport{file: file}
	if err := unix.Fstat(int(file.Fd()), &source.info); err != nil {
		return moveDiskStamp{}, err
	}
	image, err := inspectBackupQCOW2(ctx, source)
	if err != nil {
		return moveDiskStamp{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	if len(image.Snapshots) > 0 {
		return moveDiskStamp{}, ErrDataDiskRemovalSnapshots
	}
	return stampMoveDisk(file)
}

func finishDataDiskRemoval(definitions string, vm Definition, directory managedDataDiskDirectory, record dataDiskRemovalRecord) error {
	published := vm.Revision() == record.After
	if !published && vm.Revision() != record.Spec.Revision {
		return ErrDataDiskRemovalConflict
	}
	after, err := releaseVMDataDisk(vm, record.Disk, record.Spec.OperationID)
	if err != nil {
		return err
	}
	if after.Revision() != record.After {
		return ErrDataDiskRemovalConflict
	}
	staged, err := stageDataDiskRemoval(directory.directory, record, published)
	if err != nil {
		return err
	}
	if staged != nil {
		defer staged.Close()
	}
	if !published {
		if err := CommitEdit(definitions, after); err != nil {
			return err
		}
	}
	if staged != nil {
		if err := changeApprovedDataDiskPath(directory.directory, staged, record.stagedName(), ""); err != nil {
			return err
		}
	}
	if err := directory.directory.Sync(); err != nil {
		return err
	}
	return directory.removeEmptyMountedDirectory()
}

func stageDataDiskRemoval(directory *os.File, record dataDiskRemovalRecord, published bool) (_ *os.File, err error) {
	staged, err := openManagedDataDiskFile(directory, record.stagedName(), record.Disk, os.O_RDONLY)
	switch {
	case err == nil:
		defer func() {
			if err != nil {
				staged.Close()
			}
		}()
		stamp, err := stampMoveDisk(staged)
		if err != nil || stamp != record.Stamp {
			return nil, errors.Join(ErrDataDiskRemovalConflict, err)
		}
		if err := verifyOriginalDataDiskAbsent(directory, record.Disk); err != nil {
			return nil, err
		}
		return staged, directory.Sync()
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	case published:
		return nil, verifyOriginalDataDiskAbsent(directory, record.Disk)
	}
	original, err := openManagedDataDiskFile(directory, record.Disk.fileName(), record.Disk, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			original.Close()
		}
	}()
	stamp, err := stampMoveDisk(original)
	if err != nil || stamp != record.Stamp {
		return nil, errors.Join(ErrDataDiskRemovalConflict, err)
	}
	if err := changeApprovedDataDiskPath(directory, original, record.Disk.fileName(), record.stagedName()); err != nil {
		return nil, err
	}
	return original, directory.Sync()
}

func verifyOriginalDataDiskAbsent(directory *os.File, disk VMDataDisk) error {
	var stat unix.Stat_t
	err := unix.Fstatat(int(directory.Fd()), disk.fileName(), &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.Join(ErrDataDiskRemovalConflict, err)
}

func changeApprovedDataDiskPath(directory, file *os.File, name, staged string) error {
	var approved, current unix.Stat_t
	dir := int(directory.Fd())
	if err := unix.Fstat(int(file.Fd()), &approved); err != nil {
		return err
	}
	if err := unix.Fstatat(dir, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if approved.Dev != current.Dev || approved.Ino != current.Ino || current.Nlink != 1 {
		return ErrDataDiskRemovalConflict
	}
	if staged == "" {
		return unix.Unlinkat(dir, name, 0)
	}
	return unix.Renameat2(dir, name, dir, staged, unix.RENAME_NOREPLACE)
}

func confirmRemovedDataDiskDirectory(ctx context.Context, record dataDiskRemovalRecord) error {
	store, err := backup.OpenVMDataStore(ctx, record.Disk.StorageID, false)
	if err != nil {
		return err
	}
	defer store.Close()
	var stat unix.Stat_t
	err = unix.Fstatat(int(store.Fd()), record.Disk.mountedLocation().directory(record.Spec.VMID), &stat, unix.AT_SYMLINK_NOFOLLOW)
	if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrDataDiskRemovalConflict, err)
	}
	return store.Sync()
}
