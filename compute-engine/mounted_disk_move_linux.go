package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

type localMoveDisk struct {
	Store  string
	Data   VMDataDisk          `json:",omitzero"`
	Volume storage.VMVolumeRef `json:",omitzero"`
}

func (disk localMoveDisk) format() string {
	if disk.Volume.Valid() {
		return "raw"
	}
	return "qcow2"
}

func (disk localMoveDisk) fileDriver() string {
	if disk.Volume.Valid() {
		return "host_device"
	}
	return "file"
}

func (disk localMoveDisk) name(vmID string) string {
	switch {
	case disk.Data != (VMDataDisk{}):
		return disk.Data.fileName()
	case disk.Store != "":
		return mountedSystemDiskName(vmID)
	default:
		return "disk.qcow2"
	}
}

func (disk localMoveDisk) directory(ctx context.Context, vmID string) (*os.File, error) {
	if disk.Store == "" {
		layout, err := InspectVMState("/var/lib", vmID)
		if err != nil {
			return nil, err
		}
		if !layout.Directory {
			return nil, os.ErrNotExist
		}
		fd, err := unix.Open(layout.directoryPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), layout.directoryPath), nil
	}
	if disk.Data == (VMDataDisk{}) {
		return backup.OpenVMSystemStore(ctx, disk.Store, false)
	}
	store, err := backup.OpenVMDataStore(ctx, disk.Store, false)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	directory, err := openMountedDataDirectory(store, disk.Data.mountedLocation().directory(vmID))
	if err != nil {
		return nil, err
	}
	if err := checkMountedDataRequest(directory, disk.Data.StorageGeneration); err != nil {
		directory.Close()
		return nil, err
	}
	return directory, nil
}

func (disk localMoveDisk) open(directory *os.File, vm Definition, access int, alternativeSizes ...uint64) (*os.File, error) {
	if disk.Store != "" && disk.Data == (VMDataDisk{}) {
		vm.SystemDiskStorageID = disk.Store
		return openSystemDiskInStore(directory, vm, access)
	}
	if disk.Store != "" {
		return openMountedDataFile(directory, disk.Data, access, alternativeSizes...)
	}
	fd, err := unix.Openat2(int(directory.Fd()), disk.name(vm.ID), &unix.OpenHow{
		Flags:   uint64(access | unix.O_NONBLOCK | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), disk.name(vm.ID))
	if disk.Data != (VMDataDisk{}) {
		err = checkVMDataDisk(file, disk.Data, alternativeSizes...)
	} else if info, statErr := file.Stat(); statErr != nil || !info.Mode().IsRegular() ||
		info.Mode().Perm()&0077 != 0 || !managedQCOW2Capacity(file, vm.SystemDiskBytes()) {
		err = errors.Join(ErrStorageMoveConflict, statErr)
	} else {
		vm.SystemDiskStorageID, vm.ZFSVolume = "", storage.VMVolumeRef{}
		err = validateImportedDisk(directory.Name(), vm)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (disk localMoveDisk) opened(ctx context.Context, vm Definition, access int) (*os.File, error) {
	if disk.Volume.Valid() {
		if access == os.O_RDWR {
			return storage.OpenVMVolumeDevice(ctx, vm.ID, disk.Volume, vm.SystemDiskBytes())
		}
		return storage.OpenVMVolumeForRead(ctx, vm.ID, disk.Volume, vm.SystemDiskBytes())
	}
	directory, err := disk.directory(ctx, vm.ID)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	return disk.open(directory, vm, access)
}

type moveDiskStamp struct {
	Filesystem [2]int32
	Inode      uint64
}

func stampMoveDisk(file *os.File) (moveDiskStamp, error) {
	var metadata unix.Stat_t
	fd := int(file.Fd())
	if err := unix.Fstat(fd, &metadata); err != nil || metadata.Mode&unix.S_IFMT != unix.S_IFREG || metadata.Nlink != 1 {
		return moveDiskStamp{}, errors.Join(ErrStorageMoveConflict, err)
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return moveDiskStamp{}, err
	}
	return moveDiskStamp{Filesystem: fs.Fsid.Val, Inode: metadata.Ino}, nil
}

func (disk localMoveDisk) provision(ctx context.Context, vm Definition, operation string) error {
	if disk.Store == "" {
		return ErrStorageMoveConflict
	}
	if disk.Data != (VMDataDisk{}) {
		return provisionMountedVMDataDisk(ctx, vm.ID, disk.Data)
	}
	return provisionMountedSystemDisk(ctx, withMoveDisk(vm, disk), operation)
}

func (disk localMoveDisk) openedTarget(ctx context.Context, vm Definition, operation string) (*os.File, error) {
	if disk.Volume.Valid() {
		volume, err := storage.ReadMixedMoveVolume(ctx, vm.ID, disk.Volume.PoolGUID, mixedMoveIdentity(vm.ID, operation))
		if err != nil || volume.Ref != disk.Volume || volume.SizeBytes != vm.SystemDiskBytes() {
			return nil, errors.Join(ErrStorageMoveConflict, err)
		}
		return disk.opened(ctx, vm, os.O_RDWR)
	}
	file, err := disk.opened(ctx, vm, os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if disk.Data == (VMDataDisk{}) {
		if err := verifySystemDiskMoveOwner(file, operation); err != nil {
			file.Close()
			return nil, err
		}
	}
	return file, nil
}

func (move localMoveJournal) openTarget(ctx context.Context, vm Definition, operation string, live bool) (*os.File, error) {
	var file *os.File
	if live || move.Target.Volume.Valid() {
		var err error
		file, err = move.Target.openedTarget(ctx, vm, operation)
		if err != nil {
			return nil, err
		}
	} else {
		// An interrupted byte-for-byte copy can leave a partial QCOW2
		// header. Reopen only the durable target inode to repeat it.
		directory, err := move.Target.directory(ctx, vm.ID)
		if err != nil {
			return nil, err
		}
		defer directory.Close()
		name := move.Target.name(vm.ID)
		fd, err := unix.Openat2(int(directory.Fd()), name, &unix.OpenHow{
			Flags:   unix.O_RDWR | unix.O_NONBLOCK | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
		})
		if err != nil {
			return nil, err
		}
		file = os.NewFile(uintptr(fd), name)
		if move.Target.Data == (VMDataDisk{}) {
			if err := verifySystemDiskMoveOwner(file, operation); err != nil {
				file.Close()
				return nil, err
			}
		}
	}
	if err := move.Target.verify(file, move.TargetStamp, vm.SystemDiskBytes(), true); err != nil {
		file.Close()
		return nil, err
	}
	if live {
		if err := lockZFSSystemDisk(ctx, file); err != nil {
			file.Close()
			return nil, err
		}
	}
	return file, nil
}

func mixedMoveIdentity(vmID, operation string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("bbhyper-disk-move-zvol/v1/"+vmID+"/"+operation)))
}

func withMoveDisk(vm Definition, disk localMoveDisk) Definition {
	if disk.Data != (VMDataDisk{}) {
		vm.DataDisks[disk.Data.Slot-1] = disk.Data
		return vm
	}
	if vm.ZFSVolume != disk.Volume {
		vm.StorageMove = StorageMoveReceipt{}
		vm.StoragePolicy = StoragePolicyAssignment{}
	}
	vm.SystemDiskStorageID, vm.ZFSVolume = disk.Store, disk.Volume
	if vm.Version == Version && disk.Volume.Valid() {
		vm.Version = ZFSVolumeVersion
	}
	if vm.Version == ZFSVolumeVersion && !disk.Volume.Valid() {
		vm.Version = Version
	}
	if vm.FileStorageMove.FileMove.DataDiskID == "" {
		vm.FileStorageMove = StorageMoveReceipt{}
	}
	return vm
}

func (disk localMoveDisk) verify(file *os.File, stamp moveDiskStamp, bytes uint64, writable bool) error {
	if disk.Volume.Valid() {
		if writable {
			return storage.CheckVMVolumeDevice(file, bytes)
		}
		return storage.CheckVMVolumeReadHandle(file, bytes)
	}
	return verifyMoveDiskStamp(file, stamp)
}

func verifyNoConversionSnapshots(file *os.File) error {
	// The QCOW2 header stores the internal snapshot count at offset 60.
	var count [4]byte
	if _, err := file.ReadAt(count[:], 60); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(count[:]) != 0 {
		return errMixedMoveSnapshots
	}
	return nil
}

func copyMixedDisk(ctx context.Context, source, target *os.File, from, to string) error {
	if err := lockZFSSystemDisk(ctx, source); err != nil {
		return err
	}
	if err := lockZFSSystemDisk(ctx, target); err != nil {
		return err
	}
	if from == "qcow2" {
		if err := verifyNoConversionSnapshots(source); err != nil {
			return err
		}
	}
	files := []*os.File{source, target}
	options := []string{"convert", "-n", "-f", from, "-O", to}
	if to == "raw" {
		// Previous attempts may have written to a reserved zvol. Rewrite
		// zeroes as well as allocated regions on every attempt.
		options = append(options, "-S", "0")
	}
	if _, err := runDiskImport(ctx, files, append(options, importSource, importTarget)...); err != nil {
		return err
	}
	if err := target.Sync(); err != nil {
		return err
	}
	_, err := runDiskImport(ctx, files, "compare", "-f", from, "-F", to, importSource, importTarget)
	return err
}

func localMoveDestination(disk localMoveDisk, vmID, store, operation string) localMoveDisk {
	target := localMoveDisk{Store: store, Data: disk.Data}
	if target.Data != (VMDataDisk{}) {
		target.Data.StorageID = store
		target.Data.StorageGeneration = fmt.Sprintf("%x", sha256.Sum256([]byte("bbhyper-disk-move/v1/"+vmID+"/"+operation)))
	}
	return target
}

// Copy an offline QCOW2 file intact, including its internal snapshots and CBT
// metadata. Reflink/sparse copy keeps unallocated areas thin.
func copyStoppedLocalDisk(ctx context.Context, source, target *os.File, vmID, diskID string) error {
	sourceInfo, err := source.Stat()
	if err != nil {
		return err
	}
	if err := lockZFSSystemDisk(ctx, source); err != nil {
		return err
	}
	if err := lockZFSSystemDisk(ctx, target); err != nil {
		return err
	}
	// A retry may find a previously copied target. Invalidate its checkpoint
	// before modifying any data and only reissue it after the copy completes.
	if err := clearBackupCheckpointIdentity(target); err != nil {
		return err
	}
	command := exec.CommandContext(ctx, "/usr/bin/cp", "--reflink=auto", "--sparse=always", "--", importSource, importTarget)
	command.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/bin"}
	command.ExtraFiles = []*os.File{source, target}
	if output, err := command.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if bytes.Contains(output, []byte("No space left on device")) || bytes.Contains(output, []byte("Disk quota exceeded")) {
			return errors.Join(ErrDiskCapacity, err)
		}
		return fmt.Errorf("copy offline QCOW2: %w: %s", err, bytes.TrimSpace(output))
	}
	now, err := source.Stat()
	if err != nil || now.Size() != sourceInfo.Size() || !now.ModTime().Equal(sourceInfo.ModTime()) {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	copied, err := target.Stat()
	if err != nil || copied.Size() != sourceInfo.Size() {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(source.Fd()), &info); err != nil {
		return err
	}
	origin := backupCheckpointIdentity(diskConverterInput(source, info), vmID, diskID)
	if err := setBackupCheckpointIdentity(target, vmID, diskID, origin); err != nil {
		fmt.Fprintln(os.Stderr, "could not preserve backup checkpoint identity, next backup will read the full disk:", err)
	}
	return target.Sync()
}

func (disk localMoveDisk) retire(ctx context.Context, vm Definition, stamp moveDiskStamp) error {
	if disk.Volume.Valid() {
		if err := storage.CheckVMVolumeDeletion(ctx, vm.ID, disk.Volume, vm.SystemDiskBytes()); err != nil {
			if errors.Is(err, storage.ErrVMVolumeNotFound) {
				return nil
			}
			return err
		}
		return storage.DestroyVMVolume(ctx, vm.ID, disk.Volume)
	}
	directory, err := disk.directory(ctx, vm.ID)
	if err != nil {
		// A missing file on an attested mounted store is different from
		// a store that cannot currently be opened.
		if errors.Is(err, os.ErrNotExist) && !errors.Is(err, backup.ErrLocalBackupStorage) {
			return nil
		}
		return err
	}
	defer directory.Close()
	file, err := disk.open(directory, vm, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return directory.Sync()
	}
	if err != nil {
		return err
	}
	defer file.Close()
	exact, err := stampMoveDisk(file)
	if err != nil || exact != stamp {
		return errors.Join(ErrStorageMoveConflict, err)
	}
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		return err
	}
	name := disk.name(vm.ID)
	fd := int(directory.Fd())
	var observed, open unix.Stat_t
	if unix.Fstatat(fd, name, &observed, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		unix.Fstat(int(file.Fd()), &open) != nil || open.Dev != observed.Dev || open.Ino != observed.Ino {
		return ErrStorageMoveConflict
	}
	if err := unix.Unlinkat(fd, name, 0); err != nil {
		return err
	}
	if err := directory.Sync(); err != nil {
		return err
	}
	if disk.Store == "" || disk.Data == (VMDataDisk{}) {
		return nil
	}
	store, err := backup.OpenVMDataStore(ctx, disk.Store, false)
	if err != nil {
		return err
	}
	defer store.Close()
	generation := disk.Data.mountedLocation().directory(vm.ID)
	if err := unix.Unlinkat(int(store.Fd()), generation, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOTEMPTY) {
		return err
	}
	return store.Sync()
}
