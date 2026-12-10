//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// SetVMDataDiskConnection changes the guest assignment under its definition
// lock. Reconnecting always verifies the original file and never provisions it.
func SetVMDataDiskConnection(ctx context.Context, definitions, stateRoot string,
	vm Definition, diskID, operationID, runtime string, connected bool,
) (Definition, error) {
	if !ValidID(diskID) || !ValidID(operationID) {
		return Definition{}, ErrVMDataDiskConflict
	}
	if vm.Clustered() || !vm.DataDiskController {
		return Definition{}, ErrVMDataDiskUnsupported
	}
	if runtime != "stopped" && runtime != "failed" {
		return Definition{}, ErrVMDataDiskInactive
	}
	if err := CheckVMOwnership(ctx, vm); err != nil {
		return Definition{}, err
	}
	if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
		return Definition{}, err
	}
	for slot, disk := range vm.DataDisks {
		if disk.ID != diskID {
			continue
		}
		if connected {
			if err := checkDataDiskForReconnection(ctx, stateRoot, vm.ID, disk); err != nil {
				return Definition{}, errors.Join(ErrVMDataDiskUnavailable, err)
			}
		}
		disk.Disconnected = !connected
		vm.DataDisks[slot] = disk
		vm.LastEditID = operationID
		vm.setDataDiskConnectionVersion()
		if err := CommitEdit(definitions, vm); err != nil {
			return Definition{}, err
		}
		return vm, nil
	}
	return Definition{}, ErrVMDataDiskConflict
}

func checkDataDiskForReconnection(ctx context.Context, stateRoot, vmID string, disk VMDataDisk) error {
	var state string
	if disk.StorageID == "" {
		layout, err := InspectVMState(stateRoot, vmID)
		if err != nil {
			return err
		}
		if !layout.Directory {
			return ErrVMStateLayout
		}
		state = layout.directoryPath
	} else if !mountedVMDataReady() {
		return ErrVMDataDiskUnsupported
	}
	file, err := openAttachedVMDataDisk(ctx, vmID, state, disk)
	if err != nil {
		return err
	}
	return file.Close()
}

// AttachVMDataDisk records the intended disk before QEMU can see it.
// The caller holds the definition lock and serializes VM jobs with migration.
func AttachVMDataDisk(ctx context.Context, vm Definition, disk VMDataDisk, runtime string) (Definition, error) {
	if !disk.Valid() || disk.Disconnected || !vm.DataDiskController ||
		disk.StorageID != "" && (disk.StorageGeneration == "" || !mountedVMDataReady()) {
		return Definition{}, ErrVMDataDiskUnsupported
	}
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	if err := CheckVMOwnership(ctx, vm); err != nil {
		return Definition{}, err
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm.ID); err != nil {
		return Definition{}, err
	}
	return attachLocalVMDataDisk(ctx, DefinitionsDir, "/var/lib", SocketPath(vm.ID), vm, disk, runtime)
}

func attachLocalVMDataDisk(ctx context.Context, definitions, stateRoot, socket string, vm Definition, disk VMDataDisk, runtime string) (Definition, error) {
	switch runtime {
	case "running":
		if _, err := observeLiveDataDisk(ctx, socket, disk); err != nil {
			return Definition{}, err
		}
	case "stopped", "failed":
	default:
		return Definition{}, ErrVMDataDiskInactive
	}

	state, err := vmDataDiskStateDirectory(stateRoot, vm.ID, runtime != "running")
	if err != nil {
		return Definition{}, err
	}
	saved, err := recordLocalVMDataDisk(ctx, definitions, state, vm, disk)
	if err != nil {
		return Definition{}, err
	}
	if runtime == "running" {
		if err := applyLiveDataDisk(ctx, socket, disk, func() (*os.File, error) {
			return openAttachedVMDataDisk(ctx, vm.ID, state, disk)
		}); err != nil {
			return saved, errors.Join(ErrVMDataDiskPending, err)
		}
	}
	return saved, nil
}

func vmDataDiskStateDirectory(stateRoot, id string, create bool) (string, error) {
	layout, err := InspectVMState(stateRoot, id)
	if err != nil || layout.Directory {
		return layout.directoryPath, err
	}
	if !create {
		return "", ErrVMStateLayout
	}
	private := filepath.Join(stateRoot, "private")
	if err := os.Mkdir(private, 0700); err == nil {
		if err := SyncDefinitions(stateRoot); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if err := requirePrivateVMStateRoot(private); err != nil {
		return "", err
	}
	state := filepath.Join(private, "bbhyper-guest-"+id)
	if err := os.Mkdir(state, 0700); err != nil {
		return "", err
	}
	return state, SyncDefinitions(private)
}

func openAttachedVMDataDisk(ctx context.Context, vmID, state string, disk VMDataDisk) (*os.File, error) {
	if disk.StorageID != "" {
		return openMountedVMDataDisk(ctx, vmID, disk, unix.O_RDWR)
	}
	return openVMDataDisk(state, disk)
}

func recordLocalVMDataDisk(ctx context.Context, definitions, state string, vm Definition, disk VMDataDisk) (Definition, error) {
	existing := vm.DataDisks[disk.Slot-1]
	if existing == disk {
		// Once the definition refers to a disk, losing the file must never
		// cause a replay to create a fresh, empty disk.
		file, err := openAttachedVMDataDisk(ctx, vm.ID, state, disk)
		if err != nil {
			return Definition{}, err
		}
		if err := file.Close(); err != nil {
			return Definition{}, err
		}
		return vm, SyncDefinitions(definitions)
	}
	if existing != (VMDataDisk{}) {
		return Definition{}, ErrVMDataDiskConflict
	}
	vm.DataDisks[disk.Slot-1] = disk
	vm.LastEditID = disk.ID
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	var err error
	if disk.StorageID != "" {
		err = provisionMountedVMDataDisk(ctx, vm.ID, disk)
	} else {
		err = provisionVMDataDisk(ctx, state, disk)
	}
	if err != nil {
		return Definition{}, err
	}
	if err := CommitEdit(definitions, vm); err != nil {
		return Definition{}, err
	}
	return vm, nil
}
