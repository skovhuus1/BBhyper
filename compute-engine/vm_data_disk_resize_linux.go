//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

type dataDiskResizeRecord struct {
	Request  VMDataDiskResize
	Original VMDataDisk
	Stamp    moveDiskStamp
}

func VMDataDiskToolsReady() bool {
	return runtimeFile(imageTool) == nil && runtimeFile(diskConverter) == nil
}

func dataDiskResizeName(vmID string) string { return ".data-disk-resize-" + vmID + ".json" }

func ensureDataDiskResizeIdle(definitions, vmID string) error {
	_, err := os.Lstat(filepath.Join(definitions, dataDiskResizeName(vmID)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	default:
		return errors.Join(ErrDataDiskResizeInProgress, ErrVMStorageMoveInProgress)
	}
}

// ResizeVMDataDisk commits the new capacity after verifying the original
// image. The caller serializes the operation with the definition lock.
func ResizeVMDataDisk(ctx context.Context, definitions string, vm Definition, request VMDataDiskResize) (Definition, error) {
	if !request.Valid(vm.ID) || vm.Clustered() || vm.UbuntuAutoinstall && vm.FinishedInstallation == (ISOAttachment{}) {
		return Definition{}, ErrDiskResizeUnsupported
	}
	var selected VMDataDisk
	for _, disk := range vm.DataDisks {
		if disk.ID == request.DiskID {
			selected = disk
		}
		if disk.LastResizeID == request.OperationID && (disk.ID != request.DiskID || disk.SizeGiB != request.SizeGiB) {
			return Definition{}, ErrDataDiskResizeConflict
		}
	}
	if selected == (VMDataDisk{}) || vm.LastDiskResizeID == request.OperationID {
		return Definition{}, ErrDataDiskResizeConflict
	}
	name := dataDiskResizeName(vm.ID)
	var record dataDiskResizeRecord
	err := readPrivateJobRecord(definitions, name, &record)
	pending := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Definition{}, errors.Join(ErrDiskResizeUnverified, err)
	}
	if selected.LastResizeID == request.OperationID {
		if pending && record.Request == request {
			if record.resizedDisk() != selected {
				return Definition{}, ErrDataDiskResizeConflict
			}
			return vm, finishDataDiskResize(definitions, name)
		}
		return vm, SyncDefinitions(definitions)
	}
	if vm.Revision() != request.Revision {
		return Definition{}, ErrDataDiskResizeConflict
	}
	if request.SizeGiB <= selected.SizeGiB {
		return Definition{}, ErrDiskResizeSize
	}
	if pending {
		if record.Request != request || record.Original != selected || record.Stamp.Inode == 0 {
			return Definition{}, ErrDataDiskResizeConflict
		}
	} else {
		if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
			return Definition{}, err
		}
		record = dataDiskResizeRecord{Request: request, Original: selected}
	}
	saved, err := applyDataDiskResize(ctx, definitions, vm, record, pending)
	if err != nil {
		return Definition{}, err
	}
	return saved, finishDataDiskResize(definitions, name)
}

func (record dataDiskResizeRecord) resizedDisk() VMDataDisk {
	disk := record.Original
	disk.SizeGiB, disk.LastResizeID = record.Request.SizeGiB, record.Request.OperationID
	return disk
}

func applyDataDiskResize(ctx context.Context, definitions string, vm Definition, record dataDiskResizeRecord,
	pending bool,
) (_ Definition, err error) {
	defer func() {
		if pending && err != nil {
			err = errors.Join(ErrDiskResizeUnverified, err)
		}
	}()
	disk := record.Original
	target := record.Request.SizeGiB << 30
	state, err := PowerState(ctx, vm.ID)
	if err != nil {
		return Definition{}, err
	}
	if state != "running" && state != "stopped" && state != "failed" || state == "running" && disk.Disconnected {
		return Definition{}, ErrDataDiskResizeState
	}
	image := localMoveDisk{Store: disk.StorageID, Data: disk}
	directory, err := image.directory(ctx, vm.ID)
	if err != nil {
		return Definition{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	defer directory.Close()
	var alternatives []uint64
	if pending {
		alternatives = []uint64{target}
	}
	file, err := image.open(directory, vm, os.O_RDWR, alternatives...)
	if err != nil {
		return Definition{}, errors.Join(ErrVMDataDiskUnavailable, err)
	}
	defer file.Close()
	stamp, err := stampMoveDisk(file)
	if err != nil {
		return Definition{}, err
	}
	if pending {
		if record.Stamp != stamp {
			return Definition{}, ErrDataDiskResizeConflict
		}
		if err := SyncDefinitions(definitions); err != nil {
			return Definition{}, err
		}
	}
	prepare := func() error {
		if pending {
			return nil
		}
		record.Stamp = stamp
		pending = true
		return writePrivateJobRecord(definitions, dataDiskResizeName(vm.ID), record)
	}
	if state == "running" {
		err = growRunningDataDisk(ctx, SocketPath(vm.ID), file, disk, target, prepare)
	} else {
		err = growStoppedDataDisk(ctx, file, disk, target, prepare)
	}
	if err != nil {
		return Definition{}, err
	}
	if !managedQCOW2Capacity(file, target) {
		return Definition{}, ErrDiskResizeUnverified
	}
	if err := file.Sync(); err != nil {
		return Definition{}, err
	}
	if !pending {
		return Definition{}, ErrDiskResizeUnverified
	}
	vm.DataDisks[disk.Slot-1] = record.resizedDisk()
	return vm, CommitEdit(definitions, vm)
}

func growRunningDataDisk(ctx context.Context, socket string, file *os.File, disk VMDataDisk, target uint64, prepare func() error) error {
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		state, err := monitor.dataDiskRuntime(disk, target)
		if errors.Is(err, ErrVMDataDiskUnsupported) || errors.Is(err, ErrVMDataDiskInactive) {
			return ErrDataDiskResizeState
		}
		if err != nil {
			return err
		}
		if !state.attached {
			return ErrDataDiskResizeState
		}
		if err := verifyLiveDataDiskFile(monitor, file, state.fd); err != nil {
			return err
		}
		if !state.medium.Image.supportsGrowth() {
			return ErrDiskResizeUnsupported
		}
		if state.medium.Image.VirtualSize == target {
			return nil
		}
		if err := ensureNoBlockJobs(monitor); err != nil {
			return err
		}
		names, err := runtimeResizeBitmapNames(state.medium.Bitmaps)
		if err != nil {
			return err
		}
		if err := prepare(); err != nil {
			return err
		}
		node := state.medium.Name
		if err := monitor.removeDiskBitmaps(node, names); err != nil {
			return err
		}
		if err := monitor.callWith("block_resize", map[string]any{"node-name": node, "size": target}, nil); err != nil {
			return err
		}
		observed, err := monitor.dataDiskRuntime(disk, target)
		if err != nil {
			return err
		}
		if !observed.attached || observed.medium.Name != node || observed.medium.Image.VirtualSize != target {
			return ErrDiskResizeUnverified
		}
		return nil
	})
}

func verifyLiveDataDiskFile(monitor *qmp, file *os.File, fd int) error {
	if fd < 3 {
		return ErrVMDataDiskUnavailable
	}
	pid, err := qmpPeerPID(monitor)
	if err != nil {
		return err
	}
	actual, err := os.Stat(fmt.Sprintf("/proc/%d/fd/%d", pid, fd))
	if err != nil {
		return errors.Join(ErrVMDataDiskUnavailable, err)
	}
	expected, err := file.Stat()
	if err != nil || !os.SameFile(actual, expected) {
		return errors.Join(ErrVMDataDiskUnavailable, err)
	}
	return nil
}

func qmpPeerPID(monitor *qmp) (int32, error) {
	conn, ok := monitor.conn.(syscall.Conn)
	if !ok {
		return 0, ErrVMDataDiskUnavailable
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var peer *unix.Ucred
	var peerErr error
	if err := raw.Control(func(socket uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(socket), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if peerErr != nil || peer == nil || peer.Pid <= 0 {
		return 0, errors.Join(ErrVMDataDiskUnavailable, peerErr)
	}
	return peer.Pid, nil
}

func growStoppedDataDisk(ctx context.Context, file *os.File, disk VMDataDisk, target uint64, prepare func() error) error {
	// Use a pinned file and the image owner's credentials, as for managed
	// QCOW2 inspection and backup metadata changes.
	source := openDiskImport{file: file}
	if err := unix.Fstat(int(file.Fd()), &source.info); err != nil {
		return err
	}
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		return err
	}
	image, err := inspectBackupQCOW2(ctx, source)
	if err != nil {
		return err
	}
	if !image.supportsGrowth() {
		return ErrDiskResizeUnsupported
	}
	if image.VirtualSize == target {
		return nil
	}
	if image.VirtualSize != disk.SizeGiB<<30 {
		return ErrDiskResizeUnverified
	}
	var invalid []string
	for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
		if !slices.Contains(bitmap.Flags, "in-use") {
			continue
		}
		if !managedBackupBitmap(bitmap.Name) {
			return ErrDiskResizeExternalBitmap
		}
		invalid = append(invalid, bitmap.Name)
	}
	if err := prepare(); err != nil {
		return err
	}
	if err := removeStoredDiskBitmaps(ctx, source, invalid); err != nil {
		return err
	}
	sandbox := diskToolSandbox{credential: diskOwnerCredential(source)}
	_, err = sandbox.image(ctx, []*os.File{file}, "resize", "-f", "qcow2", importSource, strconv.FormatUint(target, 10))
	return err
}

func finishDataDiskResize(definitions, name string) error {
	if err := SyncDefinitions(definitions); err != nil {
		return errors.Join(ErrDiskResizeUnverified, err)
	}
	if err := os.Remove(filepath.Join(definitions, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrDiskResizeUnverified, err)
	}
	if err := SyncDefinitions(definitions); err != nil {
		return errors.Join(ErrDiskResizeUnverified, err)
	}
	return nil
}
