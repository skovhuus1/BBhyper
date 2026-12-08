package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

type mountedDataRetirement struct {
	mountedDataGroup
	Request string
}

func replacementDataPlacement(recovered, previous VMDataDisks, request string) VMDataDisks {
	for slot, disk := range recovered {
		if disk == (VMDataDisk{}) {
			continue
		}
		disk.StorageID, disk.StorageGeneration = "", ""
		if location := previous[slot].StorageID; location != "" {
			disk.StorageID, disk.StorageGeneration = location, request
		}
		recovered[slot] = disk
	}
	return recovered
}

func captureMountedDataRetirements(ctx context.Context, vm Definition) ([]mountedDataRetirement, error) {
	groups := groupMountedVMData(vm.DataDisks)
	if len(groups) == 0 {
		return nil, nil
	}
	retirements := make([]mountedDataRetirement, 0, len(groups))
	for _, group := range groups {
		store, err := backup.OpenVMDataStore(ctx, group.Location.Store, false)
		if err != nil {
			return nil, err
		}
		directory, err := openMountedDataDirectory(store, group.Location.directory(vm.ID))
		store.Close()
		if err != nil {
			return nil, err
		}
		request, err := mountedDataRequest(directory)
		directory.Close()
		if err != nil {
			return nil, err
		}
		if generation := group.Location.Generation; generation != "" && generation != request {
			return nil, ErrVMDataDiskConflict
		}
		retirements = append(retirements, mountedDataRetirement{mountedDataGroup: group, Request: request})
	}
	return retirements, nil
}

func validateMountedDataRetirements(journal backupReplacement, current, restored Definition, committed bool) error {
	var previous VMDataDisks
	seen := make(map[mountedDataLocation]bool, len(journal.MountedRetirements))
	for _, old := range journal.MountedRetirements {
		location := old.Location
		if !backup.ValidID(location.Store) || !ValidMediaDigest(old.Request) || old.Request == journal.Request ||
			location.Generation != "" && location.Generation != old.Request ||
			seen[location] || old.Disks == (VMDataDisks{}) || !old.Disks.Valid(current.ID) {
			return ErrVMStateLayout
		}
		seen[location] = true
		for slot, disk := range old.Disks {
			if disk == (VMDataDisk{}) {
				continue
			}
			if previous[slot] != (VMDataDisk{}) || disk.mountedLocation() != location {
				return ErrVMStateLayout
			}
			previous[slot] = disk
		}
	}
	if !previous.Valid(current.ID) || replacementDataPlacement(restored.DataDisks, previous, journal.Request) != restored.DataDisks {
		return ErrVMStateLayout
	}
	if !committed {
		for slot, disk := range current.DataDisks {
			if disk.StorageID == "" {
				disk = VMDataDisk{}
			}
			if previous[slot] != disk {
				return ErrVMStateLayout
			}
		}
	}
	return nil
}

func releaseMountedDataRetirements(ctx context.Context, vmID string, retirements []mountedDataRetirement) error {
	for _, old := range retirements {
		if err := retireMountedDataGroup(ctx, vmID, old.mountedDataGroup, old.Request); err != nil {
			return err
		}
	}
	return nil
}
