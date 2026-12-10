package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const systemDiskIdentityAttribute = "user.bbhyper.system-disk"
const systemDiskMoveAttribute = "user.bbhyper.move-operation"
const systemDiskImportAttribute = "user.bbhyper.import-receipt"

// ProvisionMountedSystemDisk runs under the exclusive VM definition lock,
// before publishing the definition. A retry can only reuse the original disk.
func ProvisionMountedSystemDisk(ctx context.Context, vm Definition) error {
	return provisionMountedSystemDisk(ctx, vm, "")
}

func provisionMountedSystemDisk(ctx context.Context, vm Definition, operation string) error {
	if !mountedVMDataReady() || vm.SystemDiskStorageID == "" || vm.Validate() != nil ||
		(operation != "" && !ValidID(operation)) || (vm.ImportedDisk != (ImportedDisk{}) && operation == "") {
		return ErrMountedSystemDisk
	}
	store, err := backup.OpenVMSystemStore(ctx, vm.SystemDiskStorageID, true)
	if err != nil {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	defer store.Close()
	disk, err := openSystemDiskInStore(store, vm, os.O_RDONLY)
	switch {
	case err == nil:
		defer disk.Close()
		if operation != "" {
			if err := verifySystemDiskMoveOwner(disk, operation); err != nil {
				return err
			}
		}
		return store.Sync()
	case !errors.Is(err, os.ErrNotExist):
		return err
	}

	virtual := strconv.FormatUint(vm.SystemDiskBytes(), 10)
	required, err := requiredDiskBytes(ctx, virtual)
	if err != nil {
		return err
	}
	directory := fmt.Sprintf("/proc/self/fd/%d", store.Fd())
	if err := checkDiskCapacity(directory, required); err != nil {
		return err
	}
	fd, err := unix.Openat(int(store.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
		return errors.Join(ErrDiskCapacity, err)
	}
	if err != nil {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	disk = os.NewFile(uintptr(fd), "unpublished VM system disk")
	defer disk.Close()
	if err := createEmptyQCOW2On(ctx, "/proc/self/fd/3", directory, virtual, required, disk); err != nil {
		return err
	}
	if err := stampMountedSystemDisk(disk, vm); err != nil {
		return err
	}
	if operation != "" {
		if err := unix.Fsetxattr(fd, systemDiskMoveAttribute, []byte(operation), unix.XATTR_CREATE); err != nil {
			return err
		}
	}
	if err := disk.Sync(); err != nil {
		return err
	}
	if !managedQCOW2Capacity(disk, vm.SystemDiskBytes()) {
		return ErrMountedSystemDisk
	}
	current, err := backup.OpenVMSystemStore(ctx, vm.SystemDiskStorageID, false)
	if err != nil {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	defer current.Close()
	before, beforeErr := store.Stat()
	after, afterErr := current.Stat()
	if beforeErr != nil || afterErr != nil || !os.SameFile(before, after) {
		return errors.Join(ErrMountedSystemDisk, beforeErr, afterErr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file := fmt.Sprintf("/proc/self/fd/%d", fd)
	if err := unix.Linkat(unix.AT_FDCWD, file, int(store.Fd()), mountedSystemDiskName(vm.ID), unix.AT_SYMLINK_FOLLOW); err != nil {
		return err
	}
	return store.Sync()
}

func stampMountedSystemDisk(disk *os.File, vm Definition) error {
	fd := int(disk.Fd())
	if err := unix.Fsetxattr(fd, systemDiskIdentityAttribute, []byte(vm.systemDiskIdentity()), unix.XATTR_CREATE); err != nil {
		return err
	}
	if vm.ImportedDisk == (ImportedDisk{}) {
		return nil
	}
	encoded, err := json.Marshal(vm.ImportedDisk)
	if err != nil {
		return err
	}
	return unix.Fsetxattr(fd, systemDiskImportAttribute, encoded, unix.XATTR_CREATE)
}

func readMountedImport(disk *os.File) (ImportedDisk, error) {
	var payload [512]byte
	n, err := unix.Fgetxattr(int(disk.Fd()), systemDiskImportAttribute, payload[:])
	if errors.Is(err, unix.ENODATA) {
		return ImportedDisk{}, nil
	}
	if err != nil {
		return ImportedDisk{}, errors.Join(ErrMountedSystemDisk, err)
	}
	var saved ImportedDisk
	if json.Unmarshal(payload[:n], &saved) != nil || !saved.valid() {
		return ImportedDisk{}, ErrMountedSystemDisk
	}
	return saved, nil
}

func verifyMountedImport(disk *os.File, expected ImportedDisk) error {
	saved, err := readMountedImport(disk)
	if err != nil || saved != expected {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	return nil
}

func verifySystemDiskMoveOwner(file *os.File, operation string) error {
	var owner [36]byte
	n, err := unix.Fgetxattr(int(file.Fd()), systemDiskMoveAttribute, owner[:])
	if err != nil || n != len(owner) || string(owner[:]) != operation {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	return nil
}

func mountedSystemDiskName(vmID string) string { return vmID + ".qcow2" }

func openMountedSystemDisk(ctx context.Context, vm Definition, access int, additionalCapacities ...uint64) (*os.File, error) {
	if !ValidID(vm.ID) || !ValidID(vm.SystemDiskStorageID) {
		return nil, ErrMountedSystemDisk
	}
	store, err := backup.OpenVMSystemStore(ctx, vm.SystemDiskStorageID, false)
	if err != nil {
		return nil, errors.Join(ErrMountedSystemDisk, err)
	}
	defer store.Close()
	return openSystemDiskInStore(store, vm, access, additionalCapacities...)
}

func openSystemDiskInStore(store *os.File, vm Definition, access int, additionalCapacities ...uint64) (*os.File, error) {
	fileName := mountedSystemDiskName(vm.ID)
	fd, err := unix.Openat2(int(store.Fd()), fileName, &unix.OpenHow{
		Flags:   uint64(access | unix.O_NONBLOCK | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, errors.Join(ErrMountedSystemDisk, err)
	}
	file := os.NewFile(uintptr(fd), fileName)
	if err := verifyMountedSystemDiskFile(file, vm, additionalCapacities...); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// The root broker checks placement and import metadata before passing the
// descriptor. The VM's DynamicUser cannot read root-owned user attributes.
func verifyMountedSystemDiskDescriptor(file *os.File, vm Definition, additionalCapacities ...uint64) error {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Uid != 0 || stat.Nlink != 1 || stat.Mode&0777 != 0600 {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	if !managedQCOW2Capacity(file, append(additionalCapacities, vm.SystemDiskBytes())...) {
		return ErrMountedSystemDisk
	}
	return nil
}

func verifyMountedSystemDiskFile(file *os.File, vm Definition, additionalCapacities ...uint64) error {
	if err := verifyMountedSystemDiskDescriptor(file, vm, additionalCapacities...); err != nil {
		return err
	}
	var id [64]byte
	n, err := unix.Fgetxattr(int(file.Fd()), systemDiskIdentityAttribute, id[:])
	if err != nil || n != len(id) || string(id[:]) != vm.systemDiskIdentity() {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	return verifyMountedImport(file, vm.ImportedDisk)
}

func VerifyMountedSystemDisk(ctx context.Context, vm Definition) error {
	file, err := openMountedSystemDisk(ctx, vm, os.O_RDONLY)
	if err != nil {
		return err
	}
	return file.Close()
}

func resizeMountedSystemDisk(ctx context.Context, vm Definition, target uint64) error {
	state, err := PowerState(ctx, vm.ID)
	if err != nil {
		return err
	}
	if state != "running" && state != "stopped" && state != "failed" {
		return ErrDiskResizeRunning
	}
	file, err := openMountedSystemDisk(ctx, vm, os.O_RDWR, target)
	if err != nil {
		return err
	}
	defer file.Close()
	if state == "running" {
		location := vm.systemDiskLocation("")
		if err := resizeLiveDisk(ctx, SocketPath(vm.ID), location, vm.SystemDiskBytes(), target); err != nil {
			return err
		}
	}
	if !managedQCOW2Capacity(file, target) {
		if state != "running" {
			return ErrDiskResizeRunning
		}
		return ErrDiskResizeUnverified
	}
	return file.Sync()
}

func inspectMountedSystemDisk(ctx context.Context, vm Definition, layout ManagedVMState) (ManagedVMState, error) {
	if layout.Disk {
		return ManagedVMState{}, ErrVMStateLayout
	}
	file, err := openMountedSystemDisk(ctx, vm, os.O_RDONLY)
	if err != nil {
		return ManagedVMState{}, err
	}
	defer file.Close()
	layout.Disk = true
	layout.SystemDisk = observeManagedQCOW2(file)
	return layout, nil
}

func RemoveMountedSystemDisk(ctx context.Context, vm Definition) error {
	if !ValidID(vm.ID) || !ValidID(vm.SystemDiskStorageID) {
		return ErrMountedSystemDisk
	}
	store, err := backup.OpenVMSystemStore(ctx, vm.SystemDiskStorageID, false)
	if err != nil {
		return errors.Join(ErrMountedSystemDisk, err)
	}
	defer store.Close()
	disk, err := openSystemDiskInStore(store, vm, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return store.Sync()
	}
	if err != nil {
		return err
	}
	defer disk.Close()
	if err := lockZFSSystemDisk(ctx, disk); err != nil {
		return err
	}
	var active, observed unix.Stat_t
	name := mountedSystemDiskName(vm.ID)
	if unix.Fstat(int(disk.Fd()), &active) != nil ||
		unix.Fstatat(int(store.Fd()), name, &observed, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		active.Dev != observed.Dev || active.Ino != observed.Ino {
		return ErrMountedSystemDisk
	}
	if err := unix.Unlinkat(int(store.Fd()), name, 0); err != nil {
		return err
	}
	return store.Sync()
}
