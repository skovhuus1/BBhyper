//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

type liveMigrationDiskRecord struct {
	Preparation LiveMigrationPreparation     `json:"preparation"`
	Source      storage.VMVolumeRef          `json:"source"`
	PoolGUID    string                       `json:"poolGuid"`
	SizeBytes   uint64                       `json:"sizeBytes"`
	Constraints storage.VMStorageConstraints `json:"constraints"`
	VolumeGUID  string                       `json:"volumeGuid,omitempty"`
}

func liveMigrationDiskRecordName(vmID string) string { return ".migration-disk-" + vmID + ".json" }

// ReserveLiveMigrationDestinationDisk creates an isolated destination zvol
// while quorum still authorizes the named receiver. It never starts QEMU.
func ReserveLiveMigrationDestinationDisk(ctx context.Context, input LiveMigrationDiskTarget) (LiveMigrationDiskReservation, error) {
	var receipt LiveMigrationDiskReservation
	if os.Geteuid() != 0 || !input.Valid() || !trustedLiveMigrationJournal(DefinitionsDir) {
		return receipt, ErrLiveMigrationDiskReservation
	}
	vm := input.Target.Definition
	if err := validateFailoverConfiguration(vm); err != nil {
		return receipt, err
	}
	node, err := localOwnershipNode()
	if err != nil {
		return receipt, err
	}
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if err := cluster.ConfirmHostLiveMigrationPreparation(ctx, ownershipDirectory, node, input.Target.Preparation.Handoff); err != nil {
			return err
		}
		if err := checkUnreservedMigrationDestination(ctx, DefinitionsDir, vm.ID); err != nil {
			return err
		}
		if _, err := checkLiveMigrationGuestNetwork(ctx, vm, input.Target.GuestUplinkSlots); err != nil {
			return err
		}
		if err := verifyFailoverHostLayout(vm); err != nil {
			return err
		}
		receipt, err = reserveLiveMigrationDisk(ctx, DefinitionsDir, input)
		return err
	})
	if err != nil {
		return LiveMigrationDiskReservation{}, fmt.Errorf("%w: %w", ErrLiveMigrationDiskReservation, err)
	}
	return receipt, nil
}

func reserveLiveMigrationDisk(ctx context.Context, directory string, input LiveMigrationDiskTarget) (LiveMigrationDiskReservation, error) {
	var empty LiveMigrationDiskReservation
	if !input.Valid() || !trustedLiveMigrationJournal(directory) {
		return empty, ErrLiveMigrationDiskReservation
	}
	vm := input.Target.Definition
	if _, err := Load(directory, vm.ID); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return empty, ErrLiveMigrationDestinationBusy
		}
		return empty, err
	}
	plan := liveMigrationDiskRecord{
		Preparation: input.Target.Preparation, Source: vm.ZFSVolume, PoolGUID: input.PoolGUID,
		SizeBytes: vm.SystemDiskBytes(), Constraints: input.Constraints,
	}
	name := liveMigrationDiskRecordName(vm.ID)
	var recorded liveMigrationDiskRecord
	switch err := readPrivateJobRecord(directory, name, &recorded); {
	case errors.Is(err, os.ErrNotExist):
		if err := writePrivateJobRecord(directory, name, plan); err != nil {
			return empty, err
		}
	case err != nil:
		return empty, err
	default:
		plan.VolumeGUID = recorded.VolumeGUID
		if plan != recorded {
			return empty, ErrLiveMigrationDiskReservation
		}
	}
	volume, err := plan.storage().Reserve(ctx, plan.VolumeGUID)
	if err != nil {
		return empty, err
	}
	receipt := LiveMigrationDiskReservation{
		Preparation: plan.Preparation, Source: plan.Source, Destination: volume.Ref, SizeBytes: volume.SizeBytes,
	}
	if !receipt.ValidFor(input) {
		return empty, ErrLiveMigrationDiskReservation
	}
	if plan.VolumeGUID == "" {
		plan.VolumeGUID = volume.Ref.VolumeGUID
		if err := savePrivateJobRecord(directory, name, plan, true); err != nil {
			return empty, err
		}
	} else if err := SyncDefinitions(directory); err != nil {
		return empty, err
	}
	return receipt, nil
}

func (plan liveMigrationDiskRecord) storage() storage.IncomingVMVolume {
	return storage.IncomingVMVolume{
		VMID: plan.Preparation.Handoff.Previous.VM.ID, Operation: plan.Preparation.Handoff.ID,
		PoolGUID: plan.PoolGUID, SizeBytes: plan.SizeBytes, Constraints: plan.Constraints,
	}
}

func loadReservedMigrationDisk(directory string, vm Definition, preparation LiveMigrationPreparation, ref storage.VMVolumeRef) (liveMigrationDiskRecord, error) {
	var plan liveMigrationDiskRecord
	if !ref.Valid() || !preparation.matchesDefinition(vm) || ref.PoolGUID == vm.ZFSVolume.PoolGUID ||
		ref.VolumeGUID == vm.ZFSVolume.VolumeGUID || !trustedLiveMigrationJournal(directory) {
		return plan, ErrLiveMigrationDiskReservation
	}
	if err := readPrivateJobRecord(directory, liveMigrationDiskRecordName(vm.ID), &plan); err != nil {
		return liveMigrationDiskRecord{}, fmt.Errorf("%w: %w", ErrLiveMigrationDiskReservation, err)
	}
	if plan.Preparation != preparation || plan.Source != vm.ZFSVolume || plan.PoolGUID != ref.PoolGUID ||
		plan.VolumeGUID != ref.VolumeGUID || plan.SizeBytes != vm.SystemDiskBytes() || !plan.Constraints.Valid() {
		return liveMigrationDiskRecord{}, ErrLiveMigrationDiskReservation
	}
	return plan, nil
}

func checkNoLiveMigrationDiskReservation(directory, vm string) error {
	_, err := os.Lstat(filepath.Join(directory, liveMigrationDiskRecordName(vm)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	default:
		return ErrLiveMigrationDestinationBusy
	}
}

func discardLiveMigrationDiskReservation(ctx context.Context, directory string, input LiveMigrationPreparation) error {
	if !input.Valid() || !trustedLiveMigrationJournal(directory) {
		return ErrLiveMigrationDiskReservation
	}
	name := liveMigrationDiskRecordName(input.Handoff.Previous.VM.ID)
	var plan liveMigrationDiskRecord
	switch err := readPrivateJobRecord(directory, name, &plan); {
	case errors.Is(err, os.ErrNotExist):
		return SyncDefinitions(directory)
	case err != nil:
		return err
	}
	if plan.Preparation != input || !plan.Source.Valid() || plan.PoolGUID == plan.Source.PoolGUID ||
		plan.VolumeGUID == plan.Source.VolumeGUID {
		return ErrLiveMigrationDiskReservation
	}
	if err := plan.storage().Discard(ctx, plan.VolumeGUID); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(directory, name)); err != nil {
		return err
	}
	return SyncDefinitions(directory)
}
