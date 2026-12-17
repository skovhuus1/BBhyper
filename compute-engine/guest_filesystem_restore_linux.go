//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const guestFilesystemNBD = "/usr/bin/qemu-nbd"
const guestFilesystemNBDSocket = "snapshot.sock"

// RestoreGuestFilesystemDisk copies a confirmed snapshot into a new disk.
// The stopped source VM and its history remain on the original disk.
func RestoreGuestFilesystemDisk(ctx context.Context, vmID, operation, target string) (DiskConversion, error) {
	return restoreGuestFilesystemDisk(ctx, vmID, "", operation, target, nil)
}

func restoreGuestFilesystemDisk(ctx context.Context, vmID, revision, operation, target string, report func(SnapshotRestoreProgress)) (DiskConversion, error) {
	if !ValidID(vmID) || !ValidID(operation) {
		return DiskConversion{}, errors.New("provide valid VM and snapshot operation identifiers")
	}
	if os.Geteuid() != 0 {
		return DiskConversion{}, os.ErrPermission
	}
	var vm Definition
	var source openDiskImport
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		var layout ManagedVMState
		var err error
		vm, layout, err = offlineGuestFilesystemSource(ctx, vmID)
		if err != nil {
			return err
		}
		if revision != "" && vm.Revision() != revision {
			return errFilesystemRestoreSourceChanged
		}
		source, err = openColdSystemDisk(ctx, vm, layout)
		return err
	})
	if err != nil {
		return DiskConversion{}, err
	}
	defer source.file.Close()
	source.snapshotProgress = report
	source.checkBeforePublish = func() error {
		return WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
			current, layout, err := offlineGuestFilesystemSource(ctx, vmID)
			if err != nil {
				return err
			}
			disk, err := openColdSystemDisk(ctx, current, layout)
			if err != nil {
				return err
			}
			defer disk.file.Close()
			if current.Revision() != vm.Revision() || importDiskRevision(disk.info) != importDiskRevision(source.info) {
				return ErrBackupSourceChanged
			}
			return nil
		})
	}
	return restoreGuestFilesystemView(ctx, filepath.Join(guestFilesystemJobs, vmID), source, vm.SystemDiskBytes(), vmID, operation, target)
}

func offlineGuestFilesystemSource(ctx context.Context, vmID string) (Definition, ManagedVMState, error) {
	d, err := Load(DefinitionsDir, vmID)
	if err != nil {
		return Definition{}, ManagedVMState{}, err
	}
	if d.ZFSVolume.Valid() {
		return Definition{}, ManagedVMState{}, errFilesystemRestoreUnsupported
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, vmID); err != nil {
		return Definition{}, ManagedVMState{}, err
	}
	if err := CheckVMOwnership(ctx, d); err != nil {
		return Definition{}, ManagedVMState{}, err
	}
	power, err := PowerState(ctx, vmID)
	if err != nil {
		return Definition{}, ManagedVMState{}, err
	}
	if power != "stopped" {
		return Definition{}, ManagedVMState{}, ErrPowerState
	}
	layout, err := InspectVMState("/var/lib", vmID)
	return d, layout, err
}

func restoreGuestFilesystemView(ctx context.Context, directory string, disk openDiskImport, capacity uint64,
	vmID, operation, target string,
) (DiskConversion, error) {
	if !ValidID(operation) || !trustedImportDir(directory) {
		return DiskConversion{}, os.ErrPermission
	}
	confirmed, err := readFilesystemCaptureReceipt(directory, operation)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DiskConversion{}, errFilesystemRestoreGeneration
		}
		return DiskConversion{}, fmt.Errorf("read filesystem snapshot receipt: %w", err)
	}
	generationCapacity := capacity
	if confirmed.ID != "" {
		state, err := readGuestFilesystemState(directory, vmID, operation)
		if err != nil || state.SnapshotID != confirmed.ID {
			return DiskConversion{}, errors.Join(errFilesystemRestoreGeneration, err)
		}
		generationCapacity = state.Definition.SystemDiskBytes()
	}
	root, targetName, err := openDiskConversionTarget(target)
	if err != nil {
		return DiskConversion{}, err
	}
	defer root.Close()
	if disk.info.Uid != 0 || disk.info.Mode&0400 == 0 {
		if disk.snapshotProgress != nil {
			disk.snapshotProgress(SnapshotRestoreProgress{Stage: "stage"})
		}
		disk, err = stageGuestFilesystemDisk(ctx, root, disk)
		if err != nil {
			return DiskConversion{}, err
		}
		defer disk.file.Close()
	}
	info, err := inspectConversionDisk(ctx, []*os.File{disk.file}, "qcow2", importSource, importSource, true)
	if err != nil {
		return DiskConversion{}, err
	}
	if info.VirtualSize != capacity {
		return DiskConversion{}, ErrBackupSourceChanged
	}
	found := false
	for _, entry := range info.Snapshots {
		var snapshot blockSnapshot
		if json.Unmarshal(entry, &snapshot) == nil && snapshot.Name == confirmed.Name && (confirmed.ID == "" || snapshot.ID == confirmed.ID) {
			found = true
			break
		}
	}
	if !found {
		return DiskConversion{}, errFilesystemRestoreGeneration
	}
	socketDir, err := os.MkdirTemp("/tmp", "bbh-snapshot-")
	if err != nil {
		return DiskConversion{}, err
	}
	defer os.RemoveAll(socketDir)
	socketPath := filepath.Join(socketDir, guestFilesystemNBDSocket)
	server := diskToolSandbox{socketDirectory: socketDir, writeSocket: true}
	command := server.command(ctx, []*os.File{disk.file}, guestFilesystemNBD,
		"--read-only", "--persistent", "--format=qcow2",
		"--socket="+diskToolSocketDirectory+"/"+guestFilesystemNBDSocket,
		"--load-snapshot=snapshot.name="+confirmed.Name, importSource)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return DiskConversion{}, err
	}
	done := make(chan error, 1)
	go func() {
		done <- command.Wait()
		close(done)
	}()
	defer func() {
		_ = command.Process.Kill()
		<-done
	}()
	if err := waitGuestFilesystemView(ctx, socketPath, done, &stderr); err != nil {
		return DiskConversion{}, err
	}
	view := disk
	view.driver = "raw"
	view.argument = "nbd+unix:///?socket=" + diskToolSocketDirectory + "/" + guestFilesystemNBDSocket
	view.extent = view.argument
	view.size = int64(generationCapacity)
	view.managedSnapshots = false
	view.sandbox = diskToolSandbox{socketDirectory: socketDir}
	return convertOpenDiskAt(ctx, view, generationCapacity, root, targetName)
}

// The sandbox maps the caller's root UID. A stopped DynamicUser VM can leave
// its disk owned by an unmapped UID, so keep its bytes in an unnamed file on
// the destination filesystem. A reflink avoids copying blocks when supported.
func stageGuestFilesystemDisk(ctx context.Context, root *os.Root, source openDiskImport) (openDiskImport, error) {
	directory, err := root.Open(".")
	if err != nil {
		return openDiskImport{}, err
	}
	defer directory.Close()
	fd, err := unix.Openat(int(directory.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return openDiskImport{}, fmt.Errorf("stage managed snapshot disk: %w", err)
	}
	file := os.NewFile(uintptr(fd), "staged snapshot source")
	defer file.Close()
	copyDisk := exec.CommandContext(ctx, "/usr/bin/cp", "--reflink=auto", "--sparse=always", "--", importSource, importTarget)
	copyDisk.ExtraFiles = []*os.File{source.file, file}
	if output, err := copyDisk.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return openDiskImport{}, ctx.Err()
		}
		return openDiskImport{}, fmt.Errorf("stage managed snapshot disk: %w: %s", err, bytes.TrimSpace(output))
	}
	var current unix.Stat_t
	if err := unix.Fstat(int(source.file.Fd()), &current); err != nil {
		return openDiskImport{}, err
	}
	if importDiskRevision(current) != importDiskRevision(source.info) {
		return openDiskImport{}, ErrBackupSourceChanged
	}
	if err := unix.Fchmod(fd, 0400); err != nil {
		return openDiskImport{}, err
	}
	var staged unix.Stat_t
	if err := unix.Fstat(fd, &staged); err != nil {
		return openDiskImport{}, err
	}
	if staged.Size != source.info.Size {
		return openDiskImport{}, ErrBackupSourceChanged
	}
	source.file, err = os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return openDiskImport{}, err
	}
	source.info = staged
	return source, nil
}

func waitGuestFilesystemView(ctx context.Context, socket string, done <-chan error, stderr *bytes.Buffer) error {
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()
	dialer := net.Dialer{Timeout: 150 * time.Millisecond}
	for {
		connection, err := dialer.DialContext(ready, "unix", socket)
		if err == nil {
			// A socket-activated server inherits an already listening socket.
			// A successful dial can precede both QEMU startup and startup failure.
			_ = connection.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
			var greeting [8]byte
			_, err = io.ReadFull(connection, greeting[:])
			_ = connection.Close()
			if err == nil && binary.BigEndian.Uint64(greeting[:]) == nbdGreetingMagic {
				return nil
			}
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("open the private disk view: %w", ready.Err())
		case err := <-done:
			return fmt.Errorf("open the private disk view: server exited: %v: %s", err, stderr.String())
		case <-ticker.C:
		}
	}
}
