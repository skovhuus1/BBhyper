package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const mountedDataRestoreAttribute = "user.bbhyper.restore-request"

func mountedVMDataReady() bool {
	if !ZFSSystemDiskReady() {
		return false
	}
	unit, err := os.ReadFile("/etc/systemd/system/bbhyper-vm-disk@.service")
	return err == nil && strings.Contains(string(unit), "\nReadWritePaths=-/mnt/bbhyper-backup-volumes\n")
}

func VMDataStores(ctx context.Context) ([]backup.LocalBackupStorage, error) {
	if !mountedVMDataReady() {
		return nil, nil
	}
	return backup.VMDataStoreChoices(ctx)
}

func provisionMountedVMDataDisk(ctx context.Context, vmID string, disk VMDataDisk) error {
	disks := VMDataDisks{}
	disks[disk.Slot-1] = disk
	target, err := prepareMountedDataRestore(ctx, vmID,
		mountedDataGroup{Location: disk.mountedLocation(), Disks: disks}, disk.StorageGeneration)
	if err != nil {
		return err
	}
	defer target.close()
	if !target.existing {
		if err := stageEmptyMountedDataDisk(ctx, target.directory, disk); err != nil {
			return err
		}
	}
	file, err := openMountedDataFile(target.directory, disk, os.O_RDONLY)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return target.publish(ctx, disk.StorageID)
}

func stageEmptyMountedDataDisk(ctx context.Context, directory *os.File, disk VMDataDisk) error {
	// Use a single known filename in the unpublished directory. An interrupted
	// create can then remove that file before retries without removing other data.
	path := filepath.Join(fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), directory.Fd()), disk.fileName())
	virtual := strconv.FormatUint(disk.SizeGiB<<30, 10)
	required, err := requiredDiskBytes(ctx, virtual)
	if err != nil {
		return err
	}
	if err := checkDiskCapacity(filepath.Dir(path), required); err != nil {
		return err
	}
	fd, err := unix.Openat(int(directory.Fd()), disk.fileName(), unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
		return errors.Join(ErrDiskCapacity, err)
	}
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), disk.fileName())
	defer file.Close()
	if err := createEmptyQCOW2(ctx, path, virtual, required); err != nil {
		return err
	}
	if err := unix.Fsetxattr(fd, dataDiskIdentityAttribute, []byte(disk.ID), unix.XATTR_CREATE); err != nil {
		return err
	}
	return file.Sync()
}

func openMountedDataDirectory(store *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat2(int(store.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != 0 || stat.Mode&0777 != 0700 {
		unix.Close(fd)
		return nil, errors.Join(ErrVMDataDiskConflict, err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func openMountedDataFile(directory *os.File, disk VMDataDisk, access int, alternativeSizes ...uint64) (*os.File, error) {
	return openManagedDataDiskFile(directory, disk.fileName(), disk, access, alternativeSizes...)
}

func openManagedDataDiskFile(directory *os.File, name string, disk VMDataDisk, access int, alternativeSizes ...uint64) (*os.File, error) {
	fd, err := unix.Openat2(int(directory.Fd()), name, &unix.OpenHow{
		Flags:   uint64(access | unix.O_NONBLOCK | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || (disk.StorageID != "" && stat.Uid != 0) || stat.Nlink != 1 {
		file.Close()
		return nil, errors.Join(ErrVMDataDiskConflict, err)
	}
	if err := checkVMDataDisk(file, disk, alternativeSizes...); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func openMountedVMDataDisk(ctx context.Context, vmID string, disk VMDataDisk, access int) (*os.File, error) {
	if !ValidID(vmID) || !disk.Valid() || disk.StorageID == "" {
		return nil, ErrVMDataDiskConflict
	}
	store, err := backup.OpenVMDataStore(ctx, disk.StorageID, false)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return openVMDataDiskInStore(store, vmID, disk, access)
}

func openVMDataDiskInStore(store *os.File, vmID string, disk VMDataDisk, access int) (*os.File, error) {
	directory, err := openMountedDataDirectory(store, disk.mountedLocation().directory(vmID))
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	if err := checkMountedDataRequest(directory, disk.StorageGeneration); err != nil {
		return nil, err
	}
	return openMountedDataFile(directory, disk, access)
}

func verifyMountedVMDataDisks(ctx context.Context, vm Definition) error {
	for _, disk := range vm.DataDisks {
		if disk.StorageID == "" {
			continue
		}
		file, err := openMountedVMDataDisk(ctx, vm.ID, disk, os.O_RDONLY)
		if err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return nil
}

// A replacement publishes a new generation before changing the VM definition.
// The existing generation remains readable until that definition is durable.
type mountedDataLocation struct {
	Store      string
	Generation string `json:",omitempty"`
}

func (d VMDataDisk) mountedLocation() mountedDataLocation {
	return mountedDataLocation{Store: d.StorageID, Generation: d.StorageGeneration}
}

func (location mountedDataLocation) directory(vmID string) string {
	if location.Generation == "" {
		return vmID
	}
	return vmID + "-" + location.Generation
}

type mountedDataGroup struct {
	Location mountedDataLocation
	Disks    VMDataDisks
}

func groupMountedVMData(disks VMDataDisks) []mountedDataGroup {
	var groups []mountedDataGroup
	index := make(map[mountedDataLocation]int)
	for i, disk := range disks {
		if disk.StorageID == "" {
			continue
		}
		location := disk.mountedLocation()
		position, found := index[location]
		if !found {
			position = len(groups)
			index[location] = position
			groups = append(groups, mountedDataGroup{Location: location})
		}
		groups[position].Disks[i] = disk
	}
	return groups
}

type mountedDataTargets map[mountedDataLocation]*mountedDataRestore

func prepareMountedDataTargets(ctx context.Context, vm Definition, request string) (mountedDataTargets, error) {
	groups := groupMountedVMData(vm.DataDisks)
	if len(groups) == 0 {
		return nil, nil
	}
	if !ValidID(vm.ID) || !vm.DataDisks.Valid(vm.ID) || !ValidMediaDigest(request) {
		return nil, ErrVMDataDiskConflict
	}
	targets := make(mountedDataTargets, len(groups))
	for _, group := range groups {
		if group.Location.Generation != "" && group.Location.Generation != request {
			return nil, errors.Join(ErrVMDataDiskConflict, targets.close())
		}
		restore, err := prepareMountedDataRestore(ctx, vm.ID, group, request)
		if err != nil {
			return nil, errors.Join(err, targets.close())
		}
		targets[group.Location] = restore
	}
	return targets, nil
}

func (targets mountedDataTargets) publish(ctx context.Context, vm Definition) error {
	for _, group := range groupMountedVMData(vm.DataDisks) {
		if err := targets[group.Location].publish(ctx, group.Location.Store); err != nil {
			return err
		}
	}
	return nil
}

func (targets mountedDataTargets) close() error {
	var combined error
	for _, target := range targets {
		combined = errors.Join(combined, target.close())
	}
	return combined
}

type mountedDataRestore struct {
	destination, staging, request string
	disks                         VMDataDisks
	store, directory              *os.File
	existing                      bool
}

func prepareMountedDataRestore(ctx context.Context, vmID string, group mountedDataGroup, request string) (_ *mountedDataRestore, err error) {
	store, err := backup.OpenVMDataStore(ctx, group.Location.Store, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			store.Close()
		}
	}()
	restore := &mountedDataRestore{destination: group.Location.directory(vmID), staging: ".restore-" + vmID + "-" + request,
		request: request, disks: group.Disks, store: store}
	directory, err := openMountedDataDirectory(store, restore.destination)
	if err == nil {
		if err := checkMountedDataRequest(directory, request); err != nil {
			directory.Close()
			return nil, err
		}
		restore.directory, restore.existing = directory, true
		return restore, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := removeMountedDataDirectory(store, restore.staging, group.Disks, false, ""); err != nil {
		return nil, err
	}
	if err := unix.Mkdirat(int(store.Fd()), restore.staging, 0700); err != nil {
		return nil, err
	}
	directory, err = openMountedDataDirectory(store, restore.staging)
	if err != nil {
		return nil, err
	}
	restore.directory = directory
	return restore, nil
}

func mountedDataRequest(directory *os.File) (string, error) {
	var stamp [64]byte
	size, err := unix.Fgetxattr(int(directory.Fd()), mountedDataRestoreAttribute, stamp[:])
	value := string(stamp[:])
	if err != nil || size != len(stamp) || !ValidMediaDigest(value) {
		return "", errors.Join(ErrVMDataDiskConflict, err)
	}
	return value, nil
}

func checkMountedDataRequest(directory *os.File, expected string) error {
	recorded, err := mountedDataRequest(directory)
	if err != nil || expected != "" && recorded != expected {
		return errors.Join(ErrVMDataDiskConflict, err)
	}
	return nil
}

func (restore *mountedDataRestore) stageDisk(ctx context.Context, source *os.File, entry backup.File, disk VMDataDisk) error {
	if restore.existing {
		file, err := openMountedDataFile(restore.directory, disk, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer file.Close()
		return backup.CheckFile(ctx, file, entry)
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", restore.directory.Fd()))
	if err != nil {
		return err
	}
	defer root.Close()
	if err := copyBackupFile(ctx, root, disk.fileName(), source, entry.Bytes); err != nil {
		return err
	}
	if err := verifyRestoredVMDataDisk(root, disk); err != nil {
		return err
	}
	file, err := openMountedDataFile(restore.directory, disk, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	return backup.CheckFile(ctx, file, entry)
}

func (restore *mountedDataRestore) stageIndexedDisk(ctx context.Context, point *backup.Point, entry backup.File, disk VMDataDisk) error {
	directory := fmt.Sprintf("/proc/self/fd/%d", restore.directory.Fd())
	if !restore.existing {
		root, err := os.OpenRoot(directory)
		if err != nil {
			return err
		}
		defer root.Close()
		return restoreIndexedDataDisk(ctx, point, entry, disk, root)
	}
	current, err := openMountedDataFile(restore.directory, disk, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer current.Close()
	source, err := point.MaterializeDiskIndex(ctx, entry.Name, directory)
	if err != nil {
		return err
	}
	defer source.Close()
	_, err = runDiskImport(ctx, []*os.File{source, current}, "compare", "-f", "raw", "-F", "qcow2", importSource, importTarget)
	return err
}

func (restore *mountedDataRestore) publish(ctx context.Context, storeID string) error {
	current, err := backup.OpenVMDataStore(ctx, storeID, false)
	if err != nil {
		return err
	}
	defer current.Close()
	info, err := restore.store.Stat()
	if err != nil {
		return err
	}
	now, err := current.Stat()
	if err != nil || !os.SameFile(info, now) {
		return errors.Join(backup.ErrLocalBackupStorage, err)
	}
	if restore.existing {
		return restore.store.Sync()
	}
	if err := unix.Fsetxattr(int(restore.directory.Fd()), mountedDataRestoreAttribute, []byte(restore.request), unix.XATTR_CREATE); err != nil {
		return err
	}
	if err := restore.directory.Sync(); err != nil {
		return err
	}
	dir := int(restore.store.Fd())
	if err := unix.Renameat2(dir, restore.staging, dir, restore.destination, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	restore.existing = true
	return restore.store.Sync()
}

func (restore *mountedDataRestore) close() error {
	restore.directory.Close()
	defer restore.store.Close()
	if restore.existing {
		return nil
	}
	return removeMountedDataDirectory(restore.store, restore.staging, restore.disks, false, "")
}

func removeMountedDataDirectory(store *os.File, name string, disks VMDataDisks, verify bool, request string) error {
	directory, err := openMountedDataDirectory(store, name)
	if errors.Is(err, os.ErrNotExist) {
		return store.Sync()
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	if verify {
		if err := checkMountedDataRequest(directory, request); err != nil {
			return err
		}
	}
	fd := int(directory.Fd())
	for _, disk := range disks {
		if disk == (VMDataDisk{}) {
			continue
		}
		if verify {
			file, err := openMountedDataFile(directory, disk, os.O_RDONLY)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
		}
		if err := unix.Unlinkat(fd, disk.fileName(), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := directory.Sync(); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(store.Fd()), name, unix.AT_REMOVEDIR); err != nil {
		return err
	}
	return store.Sync()
}

func discardUnpublishedMountedData(ctx context.Context, vm Definition, request string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	return removeMountedVMDataDisks(cleanup, vm, request)
}

// RemoveMountedVMDataDisks is called after the approved deletion is persisted.
func RemoveMountedVMDataDisks(ctx context.Context, vm Definition) error {
	return removeMountedVMDataDisks(ctx, vm, "")
}

func removeMountedVMDataDisks(ctx context.Context, vm Definition, request string) error {
	if !ValidID(vm.ID) || !vm.DataDisks.Valid(vm.ID) {
		return ErrVMDataDiskConflict
	}
	var combined error
	for _, group := range groupMountedVMData(vm.DataDisks) {
		expected := request
		if expected == "" {
			expected = group.Location.Generation
		}
		combined = errors.Join(combined, retireMountedDataGroup(ctx, vm.ID, group, expected))
	}
	return combined
}

func retireMountedDataGroup(ctx context.Context, vmID string, group mountedDataGroup, request string) error {
	store, err := backup.OpenVMDataStore(ctx, group.Location.Store, false)
	if err != nil {
		return err
	}
	defer store.Close()
	return removeMountedDataDirectory(store, group.Location.directory(vmID), group.Disks, true, request)
}
