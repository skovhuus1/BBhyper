//go:build linux

package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func ReadFilesystemSnapshotCatalog(ctx context.Context, query FilesystemSnapshotCatalogQuery) (FilesystemSnapshotCatalog, error) {
	if !query.Valid() || os.Geteuid() != 0 {
		return FilesystemSnapshotCatalog{}, os.ErrPermission
	}
	catalog := FilesystemSnapshotCatalog{FilesystemSnapshotCatalogQuery: query, Generations: []string{}}
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		vm, err := Load(DefinitionsDir, query.VMID)
		if err != nil {
			return err
		}
		if vm.ZFSVolume.Valid() {
			return errFilesystemSnapshotUnavailable
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm.ID); err != nil {
			return err
		}
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		catalog.SourceRevision = vm.Revision()
		catalog.RestoreCapable = VMFilesystemSnapshotRestoreReady() && supportsSnapshotRestore(vm)
		catalog.ReplaceCapable = catalog.RestoreCapable && canReplaceSnapshot(vm)
		catalog.SourceState, err = PowerState(ctx, vm.ID)
		if err != nil {
			return err
		}
		var snapshots []blockSnapshot
		switch catalog.SourceState {
		case "stopped":
			snapshots, err = readColdFilesystemSnapshots(ctx, vm)
		case "running", "paused":
			socket := SocketPath(vm.ID)
			var identity guestFilesystemSocket
			identity, err = guestFilesystemSocketIdentity(socket)
			if err == nil {
				err = withGuestFilesystemDiskState(ctx, socket, vm.systemDiskLocation(SystemDiskPath(vm.ID)), vm.ID, identity, true, func(_ *qmp, medium blockMedium) error {
					snapshots = medium.Image.Snapshots
					return nil
				})
			}
		default:
			return ErrPowerState
		}
		if err != nil {
			return fmt.Errorf("read %s VM snapshots: %w", catalog.SourceState, err)
		}
		dir := filepath.Join(guestFilesystemJobs, vm.ID)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if !trustedImportDir(guestFilesystemJobs) || !trustedImportDir(dir) {
			return os.ErrPermission
		}
		retained, err := confirmedRotationSnapshots(dir, query.PlanID, snapshots)
		if err != nil {
			return fmt.Errorf("confirm retained VM snapshots: %w", err)
		}
		firmware := AvailableGuestFirmware()
		var unavailable bool
		for _, snapshot := range retained {
			if !snapshot.Complete {
				continue
			}
			generation := strings.TrimPrefix(snapshot.Name, "bbh-")
			if snapshot.StatePresent {
				state, err := readGuestFilesystemState(dir, vm.ID, generation)
				if err != nil || state.SnapshotID != snapshot.ID || !firmware.Supports(state.Definition.GuestFirmware) {
					unavailable = true
					continue
				}
			} else if vm.GuestFirmware.TPM2 || !firmware.Supports(vm.GuestFirmware) {
				unavailable = true
				continue
			}
			catalog.Generations = append(catalog.Generations, generation)
		}
		if unavailable && len(catalog.Generations) == 0 {
			catalog.RestoreCapable = false
		}
		return nil
	})
	return catalog, err
}

func readColdFilesystemSnapshots(ctx context.Context, vm Definition) ([]blockSnapshot, error) {
	layout, err := InspectVMState("/var/lib", vm.ID)
	if err != nil {
		return nil, err
	}
	if !layout.Disk && vm.SystemDiskStorageID == "" {
		return nil, nil
	}
	disk, err := openColdSystemDisk(ctx, vm, layout)
	if err != nil {
		return nil, fmt.Errorf("open stopped VM system disk: %w", err)
	}
	defer disk.file.Close()
	snapshots, err := readQCOW2SnapshotTable(ctx, disk.file, disk.info.Size, vm.SystemDiskBytes())
	if err != nil {
		return nil, fmt.Errorf("read stopped VM QCOW2 snapshot table: %w", err)
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(disk.file.Fd()), &after); err != nil {
		return nil, err
	}
	state, err := PowerState(ctx, vm.ID)
	if err != nil {
		return nil, err
	}
	if state != "stopped" || importDiskRevision(after) != importDiskRevision(disk.info) {
		return nil, ErrBackupSourceChanged
	}
	return snapshots, nil
}

const qcow2SnapshotEntrySize = 40

var errQCOW2SnapshotTable = errors.New("invalid or unsupported managed QCOW2 snapshot table")

func readQCOW2SnapshotIndex(disk io.ReaderAt, size int64, capacity uint64) (uint32, uint32, uint64, error) {
	const (
		headerSize        = 72
		v3FeaturesEnd     = 80
		externalOrCorrupt = 1<<1 | 1<<2
		knownIncompatible = 1<<5 - 1
	)
	var header [v3FeaturesEnd]byte
	order := binary.BigEndian
	if size < headerSize {
		return 0, 0, 0, errQCOW2SnapshotTable
	}
	if _, err := disk.ReadAt(header[:headerSize], 0); err != nil {
		return 0, 0, 0, err
	}
	version := order.Uint32(header[4:8])
	clusterBits := order.Uint32(header[20:24])
	virtualSize := order.Uint64(header[24:32])
	if order.Uint32(header[:4]) != 0x514649fb || (version != 2 && version != 3) || clusterBits < 9 || clusterBits > 21 ||
		order.Uint64(header[8:16]) != 0 || order.Uint32(header[16:20]) != 0 || order.Uint32(header[32:36]) != 0 ||
		virtualSize == 0 || capacity != 0 && virtualSize != capacity {
		return 0, 0, 0, errQCOW2SnapshotTable
	}
	if version == 3 {
		if size < 104 {
			return 0, 0, 0, errQCOW2SnapshotTable
		}
		if _, err := disk.ReadAt(header[headerSize:], headerSize); err != nil {
			return 0, 0, 0, err
		}
		features := order.Uint64(header[headerSize:])
		if features&externalOrCorrupt != 0 || features&^uint64(knownIncompatible) != 0 {
			return 0, 0, 0, errQCOW2SnapshotTable
		}
	}
	count := order.Uint32(header[60:64])
	cluster := uint64(1) << clusterBits
	table := order.Uint64(header[64:72])
	if count != 0 && (table < cluster || table%cluster != 0 || table >= uint64(size) ||
		(uint64(size)-table)/qcow2SnapshotEntrySize < uint64(count)) {
		return 0, 0, 0, errQCOW2SnapshotTable
	}
	return count, version, table, nil
}

// Read the managed snapshot names from the pinned descriptor. The stopped
// VM's disk can still belong to its systemd DynamicUser.
func readQCOW2SnapshotTable(ctx context.Context, disk io.ReaderAt, size int64, capacity uint64) ([]blockSnapshot, error) {
	const (
		managedNameSize  = len("bbh-00000000-0000-0000-0000-000000000000")
		maxManagedIDSize = 128
	)
	if capacity == 0 {
		return nil, errQCOW2SnapshotTable
	}
	count, version, table, err := readQCOW2SnapshotIndex(disk, size, capacity)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	if count > MaxFilesystemSnapshotGenerations {
		return nil, errQCOW2SnapshotTable
	}
	order := binary.BigEndian
	var snapshots []blockSnapshot
	var entry [qcow2SnapshotEntrySize]byte
	var stringsData [maxManagedIDSize + managedNameSize]byte
	offset := int64(table)
	for range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// QEMU aligns the start of each entry and can end the file after
		// the last name without writing trailing padding.
		padding := -offset & 7
		if size-offset < padding+qcow2SnapshotEntrySize {
			return nil, errQCOW2SnapshotTable
		}
		offset += padding
		if _, err := disk.ReadAt(entry[:], offset); err != nil {
			return nil, err
		}
		idSize := int64(order.Uint16(entry[12:14]))
		nameSize := int64(order.Uint16(entry[14:16]))
		extraSize := int64(order.Uint32(entry[36:40]))
		entrySize := qcow2SnapshotEntrySize + extraSize + idSize + nameSize
		if entrySize > size-offset || idSize == 0 || (version == 3 && extraSize < 16) {
			return nil, errQCOW2SnapshotTable
		}
		if nameSize == int64(managedNameSize) && idSize <= maxManagedIDSize {
			payload := stringsData[:idSize+nameSize]
			if _, err := disk.ReadAt(payload, offset+qcow2SnapshotEntrySize+extraSize); err != nil {
				return nil, err
			}
			name := string(payload[idSize:])
			if operation, ok := strings.CutPrefix(name, "bbh-"); ok && ValidID(operation) {
				snapshots = append(snapshots, blockSnapshot{ID: string(payload[:idSize]), Name: name})
			}
		}
		offset += entrySize
	}
	return snapshots, nil
}
