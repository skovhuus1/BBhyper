//go:build linux

package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

const dataDiskIdentityAttribute = "user.bbhyper.disk-id"

func prepareVMDataDiskLaunch(args []string, state string, vm Definition, existingFDs int, mounted []*os.File) ([]string, []*os.File, error) {
	if !vm.DataDiskController {
		return args, nil, nil
	}
	if len(mounted) != vm.DataDisks.bootMountedCount() {
		return nil, nil, ErrVMDataDiskConflict
	}
	args = addQEMUDataDiskController(args)
	files := make([]*os.File, 0)
	var local []*os.File
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) || disk.Disconnected {
			continue
		}
		option, err := appendQEMUDataDisk(args, disk, 3+existingFDs+len(files))
		if err != nil {
			closeVMDataDiskFiles(local)
			return nil, nil, err
		}
		var file *os.File
		if disk.StorageID == "" {
			file, err = openVMDataDisk(state, disk)
			if err != nil {
				closeVMDataDiskFiles(local)
				return nil, nil, err
			}
			local = append(local, file)
		} else {
			file, mounted = mounted[0], mounted[1:]
		}
		args = option
		files = append(files, file)
	}
	return args, files, nil
}

// provisionVMDataDisk publishes a local QCOW2 file with its identity already
// written. It is called for a new disk operation, never during VM startup.
func provisionVMDataDisk(ctx context.Context, state string, disk VMDataDisk) error {
	if !disk.Valid() || disk.StorageID != "" {
		return ErrVMDataDiskConflict
	}
	var owner unix.Stat_t
	if err := unix.Stat(state, &owner); err != nil {
		return err
	}
	if owner.Mode&unix.S_IFMT != unix.S_IFDIR {
		return ErrVMStateLayout
	}
	path := filepath.Join(state, disk.fileName())
	if err := provisionDiskWithSetup(ctx, path, disk.SizeGiB, func(file *os.File) error {
		// systemd maps the owner of the private state directory into the
		// VM service. A host-owned file would be inaccessible at next boot.
		if err := file.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
		return unix.Fsetxattr(int(file.Fd()), dataDiskIdentityAttribute, []byte(disk.ID), unix.XATTR_CREATE)
	}); err != nil {
		return err
	}
	file, err := openVMDataDisk(state, disk)
	if err != nil {
		return err
	}
	return file.Close()
}

// VerifyRetainedVMDataDisks verifies the disk identities in the VM’s managed
// state directory before retiring its definition and after the operation.
func VerifyRetainedVMDataDisks(vm Definition) error {
	state, err := InspectVMState("/var/lib", vm.ID)
	if err != nil {
		return err
	}
	if !state.Directory {
		return ErrVMStateLayout
	}
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		if disk.StorageID != "" {
			continue
		}
		file, err := openVMDataDisk(state.directoryPath, disk)
		if err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return verifyMountedVMDataDisks(context.Background(), vm)
}

func openVMDataDisk(state string, disk VMDataDisk) (*os.File, error) {
	return openVMDataDiskWithAccess(state, disk, os.O_RDWR)
}

func openVMDataDiskWithAccess(state string, disk VMDataDisk, access int) (*os.File, error) {
	if !disk.Valid() || disk.StorageID != "" {
		return nil, ErrVMDataDiskConflict
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.OpenFile(disk.fileName(), access|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err := checkVMDataDisk(file, disk); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func verifyRestoredVMDataDisk(root *os.Root, disk VMDataDisk) error {
	file, err := root.OpenFile(disk.fileName(), os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := unix.Fsetxattr(int(file.Fd()), dataDiskIdentityAttribute, []byte(disk.ID), unix.XATTR_CREATE); err != nil {
		return err
	}
	if err := checkVMDataDisk(file, disk); err != nil {
		return err
	}
	return file.Sync()
}

func checkVMDataDisk(file *os.File, disk VMDataDisk, alternativeSizes ...uint64) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return ErrVMDataDiskConflict
	}
	var id [36]byte
	n, err := unix.Fgetxattr(int(file.Fd()), dataDiskIdentityAttribute, id[:])
	if err != nil || n != len(id) || string(id[:]) != disk.ID {
		return errors.Join(ErrVMDataDiskConflict, err)
	}

	if !managedQCOW2Capacity(file, append(alternativeSizes, disk.SizeGiB<<30)...) {
		return ErrVMDataDiskConflict
	}
	return nil
}

// Check the QCOW2 v3 header before passing a managed file to QEMU. The disk
// must be self-contained. Permit the dirty bit while QEMU owns the disk.
func managedQCOW2Capacity(file *os.File, capacities ...uint64) bool {
	var header [104]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return false
	}
	if string(header[:4]) != "QFI\xfb" || binary.BigEndian.Uint32(header[4:8]) != 3 ||
		binary.BigEndian.Uint64(header[8:16]) != 0 || binary.BigEndian.Uint32(header[16:20]) != 0 ||
		binary.BigEndian.Uint32(header[32:36]) != 0 || binary.BigEndian.Uint64(header[72:80])&^uint64(1) != 0 {
		return false
	}
	size := binary.BigEndian.Uint64(header[24:32])
	return size != 0 && slices.Contains(capacities, size)
}
