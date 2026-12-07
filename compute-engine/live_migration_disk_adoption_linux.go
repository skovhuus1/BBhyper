//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

type liveMigrationDiskAdoptionRecord struct {
	Request     LiveMigrationVMRequest
	Ownership   cluster.Claim
	Reservation liveMigrationDiskRecord
	SourceMove  StorageMoveReceipt
}

type liveMigrationDiskAdoption struct {
	Record liveMigrationDiskAdoptionRecord
	Source Definition
	Target Definition
}

func liveMigrationDiskAdoptionName(operation string) string {
	return ".live-disk-adoption-" + operation + ".json"
}

// planLiveMigrationDiskAdoption reconstructs the original definition on retry
// even if CommitEdit succeeded and the caller lost the response.
func planLiveMigrationDiskAdoption(journal string, current Definition, input LiveMigrationVMRequest, claim cluster.Claim) (liveMigrationDiskAdoption, error) {
	var adoption liveMigrationDiskAdoption
	move := input.Handoff
	if !input.Valid() || !input.usesReservedDisk() || !claim.Valid() || claim.VM != move.Previous.VM ||
		claim.Owner != move.Destination || claim.Generation != move.Previous.Generation+1 ||
		!trustedLiveMigrationJournal(journal) {
		return adoption, ErrLiveMigrationDestination
	}
	var proof LiveMigrationDiskFinalization
	if err := readPrivateJobRecord(journal, liveMigrationDiskFinalizationName(move.ID), &proof); err != nil {
		return adoption, err
	}
	if proof.Destination != input || !ValidMediaDigest(proof.Binding) || !proof.hasSignature() {
		return adoption, ErrLiveMigrationDestination
	}
	preparation := LiveMigrationPreparation{Handoff: move, DefinitionRevision: input.DefinitionRevision}
	err := readPrivateJobRecord(journal, liveMigrationDiskAdoptionName(move.ID), &adoption.Record)
	switch {
	case errors.Is(err, os.ErrNotExist):
		reserved, err := loadReservedMigrationDisk(journal, current, preparation, input.DestinationDisk)
		if err != nil {
			return liveMigrationDiskAdoption{}, err
		}
		adoption.Record = liveMigrationDiskAdoptionRecord{Request: input, Ownership: claim,
			Reservation: reserved, SourceMove: current.StorageMove}
	case err != nil:
		return liveMigrationDiskAdoption{}, err
	}
	record := adoption.Record
	reserved := record.Reservation
	if record.Request != input || record.Ownership != claim || reserved.Preparation != preparation ||
		!reserved.Source.Valid() || reserved.Source.PoolGUID == input.DestinationDisk.PoolGUID ||
		reserved.Source.VolumeGUID == input.DestinationDisk.VolumeGUID || reserved.PoolGUID != input.DestinationDisk.PoolGUID ||
		reserved.VolumeGUID != input.DestinationDisk.VolumeGUID || reserved.SizeBytes != current.SystemDiskBytes() || !reserved.Constraints.Valid() {
		return liveMigrationDiskAdoption{}, ErrLiveMigrationDestination
	}
	adoption.Source = current
	switch current.Ownership {
	case move.Previous:
		if current.ZFSVolume != reserved.Source || current.StorageMove != record.SourceMove {
			return liveMigrationDiskAdoption{}, ErrLiveMigrationDestination
		}
	case claim:
		if current.ZFSVolume != input.DestinationDisk || current.StorageMove != (StorageMoveReceipt{}) {
			return liveMigrationDiskAdoption{}, ErrLiveMigrationDestination
		}
		adoption.Source.Ownership = move.Previous
		adoption.Source.ZFSVolume = reserved.Source
		adoption.Source.StorageMove = record.SourceMove
	default:
		return liveMigrationDiskAdoption{}, ErrLiveMigrationDestination
	}
	adoption.Target, err = failoverDefinition(adoption.Source, move, claim, input.DefinitionRevision)
	if err != nil {
		return liveMigrationDiskAdoption{}, err
	}
	adoption.Target.ZFSVolume = input.DestinationDisk
	// A completed local storage move is historical on the original host.
	adoption.Target.StorageMove = StorageMoveReceipt{}
	if err := adoption.Target.Validate(); err != nil {
		return liveMigrationDiskAdoption{}, err
	}
	return adoption, nil
}

func (adoption liveMigrationDiskAdoption) commit(ctx context.Context, journal string, current Definition, stage func(string)) error {
	stage("record-disk-adoption")
	record := adoption.Record
	name := liveMigrationDiskAdoptionName(record.Request.Handoff.ID)
	var saved liveMigrationDiskAdoptionRecord
	err := readPrivateJobRecord(journal, name, &saved)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := writePrivateJobRecord(journal, name, record); err != nil {
			return err
		}
	case err != nil:
		return err
	case saved != record:
		return ErrLiveMigrationDestination
	}
	stage("rename-zvol")
	disk := record.Reservation.storage()
	if _, err := disk.Adopt(ctx, record.Reservation.VolumeGUID); err != nil {
		return err
	}
	stage("open-adopted-zvol")
	device, err := storage.OpenVMVolumeForRead(ctx, adoption.Target.ID, adoption.Target.ZFSVolume, adoption.Target.SystemDiskBytes())
	if err != nil {
		return err
	}
	if err := device.Close(); err != nil {
		return err
	}
	stage("persist-disk-definition")
	if current.Revision() == adoption.Target.Revision() {
		return SyncDefinitions(journal)
	}
	return CommitEdit(journal, adoption.Target)
}

func (adoption liveMigrationDiskAdoption) removeReservation(journal string) error {
	name := liveMigrationDiskRecordName(adoption.Target.ID)
	var reserved liveMigrationDiskRecord
	err := readPrivateJobRecord(journal, name, &reserved)
	if errors.Is(err, os.ErrNotExist) {
		return SyncDefinitions(journal)
	}
	if err != nil {
		return err
	}
	if reserved != adoption.Record.Reservation {
		return ErrLiveMigrationDestination
	}
	if err := os.Remove(filepath.Join(journal, name)); err != nil {
		return err
	}
	return SyncDefinitions(journal)
}
