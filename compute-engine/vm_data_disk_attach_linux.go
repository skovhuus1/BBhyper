//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// AttachLocalVMDataDisk records the intended disk before QEMU can see it.
// The caller holds the definition lock and serializes VM jobs with migration.
func AttachLocalVMDataDisk(ctx context.Context, vm Definition, disk VMDataDisk, runtime string) (Definition, error) {
	if !disk.Valid() || disk.StorageID != "" || !vm.DataDiskController {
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

	layout, err := InspectVMState(stateRoot, vm.ID)
	if err != nil {
		return Definition{}, err
	}
	state := layout.directoryPath
	if !layout.Directory {
		if runtime == "running" {
			return Definition{}, ErrVMStateLayout
		}
		private := filepath.Join(stateRoot, "private")
		if err := os.Mkdir(private, 0700); err == nil {
			if err := SyncDefinitions(stateRoot); err != nil {
				return Definition{}, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return Definition{}, err
		}
		if err := requirePrivateVMStateRoot(private); err != nil {
			return Definition{}, err
		}
		state = filepath.Join(private, "bbhyper-guest-"+vm.ID)
		if err := os.Mkdir(state, 0700); err != nil {
			return Definition{}, err
		}
		if err := SyncDefinitions(private); err != nil {
			return Definition{}, err
		}
	}
	saved, err := recordLocalVMDataDisk(ctx, definitions, state, vm, disk)
	if err != nil {
		return Definition{}, err
	}
	if runtime == "running" {
		if err := applyLiveDataDisk(ctx, socket, disk, func() (*os.File, error) {
			return openVMDataDisk(state, disk)
		}); err != nil {
			return saved, errors.Join(ErrVMDataDiskPending, err)
		}
	}
	return saved, nil
}

func recordLocalVMDataDisk(ctx context.Context, definitions, state string, vm Definition, disk VMDataDisk) (Definition, error) {
	existing := vm.DataDisks[disk.Slot-1]
	if existing == disk {
		// Once the definition refers to a disk, losing the file must never
		// cause a replay to create a fresh, empty disk.
		file, err := openVMDataDisk(state, disk)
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
	if err := provisionVMDataDisk(ctx, state, disk); err != nil {
		return Definition{}, err
	}
	if err := CommitEdit(definitions, vm); err != nil {
		return Definition{}, err
	}
	return vm, nil
}
