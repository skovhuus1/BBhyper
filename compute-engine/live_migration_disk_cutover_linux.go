//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/cluster-engine"
)

const (
	liveMigrationDiskSealing = "sealing"
	liveMigrationDiskSealed  = "sealed"
)

func verifyLiveMigrationDiskBeforeMemory(monitor *qmp, plan LiveMigrationPeerPlan) error {
	input := plan.Stream
	if !input.Local.usesReservedDisk() && !input.Peer.usesReservedDisk() {
		if !input.Receiving {
			return checkNoLiveMigrationSourceMirror(DefinitionsDir, input.Local.Handoff.ID)
		}
		return nil
	}
	if !plan.ValidDiskTransport() {
		return cluster.ErrLiveMigrationNotReady
	}
	if !input.Receiving {
		return verifyLiveMigrationSourceMirrorReady(monitor, DefinitionsDir, input.Local, &plan)
	}
	var offer liveMigrationDiskOfferRecord
	if err := readPrivateJobRecord(liveMigrationKeyDirectory, liveMigrationDiskOfferName(input.Local.Handoff.ID), &offer); err != nil {
		return errors.Join(cluster.ErrLiveMigrationNotReady, err)
	}
	if !offer.Confirmed || !offer.Offer.ValidFor(plan) {
		return cluster.ErrLiveMigrationNotReady
	}
	disk, err := captureLiveMigrationDestinationDisk(monitor, input.Local)
	if err != nil {
		return err
	}
	exported, err := disk.exported(monitor)
	if err != nil || !exported {
		return errors.Join(cluster.ErrLiveMigrationNotReady, err)
	}
	return nil
}

func captureLiveMigrationDestinationDisk(monitor *qmp, input LiveMigrationVMRequest) (liveMigrationDisk, error) {
	reserved, err := readLiveMigrationReceiverReservation(input)
	if err != nil {
		return liveMigrationDisk{}, err
	}
	return reserved.receiverDisk(monitor)
}

func readLiveMigrationReceiverReservation(input LiveMigrationVMRequest) (liveMigrationDiskRecord, error) {
	vm, err := Load(DefinitionsDir, input.Handoff.Previous.VM.ID)
	if err != nil {
		return liveMigrationDiskRecord{}, err
	}
	preparation := LiveMigrationPreparation{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision}
	return loadReservedMigrationDisk(DefinitionsDir, vm, preparation, input.DestinationDisk)
}

func (reserved liveMigrationDiskRecord) receiverDisk(monitor *qmp) (liveMigrationDisk, error) {
	medium, err := qmpSystemDisk(monitor)
	if err != nil {
		return liveMigrationDisk{}, err
	}
	return liveMigrationDisk{operation: reserved.Preparation.Handoff.ID, size: reserved.SizeBytes,
		disk: mirrorDisk{Node: medium.Name, Set: zfsSystemDiskFDSet, Volume: reserved.VolumeGUID}}, nil
}

func verifyLiveMigrationSourceMirrorReady(monitor *qmp, journal string, input LiveMigrationVMRequest, plan *LiveMigrationPeerPlan) error {
	var record liveMigrationDiskSourceRecord
	err := readPrivateJobRecord(journal, liveMigrationDiskSourceName(input.Handoff.ID), &record)
	if errors.Is(err, os.ErrNotExist) && plan == nil {
		return nil // The shared-storage path has no mirror.
	}
	if err != nil {
		return errors.Join(cluster.ErrLiveMigrationNotReady, err)
	}
	if record.Source != input || !record.Confirmed || record.SealState != "" ||
		(plan != nil && !record.Offer.ValidFor(*plan)) {
		return cluster.ErrLiveMigrationNotReady
	}
	disk := record.mirror()
	if err := disk.verifyAttached(monitor); err != nil {
		return err
	}
	job := systemDiskMirror{Job: disk.operation}
	active, present, err := job.findJob(monitor)
	if err != nil {
		return err
	}
	if !present || active.Error != "" || active.Status == "concluded" {
		return ErrLiveMigrationTransferFailed
	}
	if active.Status != "ready" {
		return cluster.ErrLiveMigrationNotReady
	}
	return disk.verifyMirrorTarget(monitor)
}

func (record liveMigrationDiskSourceRecord) mirror() liveMigrationDisk {
	return liveMigrationDisk{operation: record.Source.Handoff.ID, disk: record.Disk, size: record.SizeBytes}
}

// sealLiveMigrationSourceDisk runs only after quorum has reserved cutover.
// The seal is durable before closing the NBD node or sending the final RAM.
func sealLiveMigrationSourceDisk(ctx context.Context, monitor *qmp, journal string, input LiveMigrationVMRequest) error {
	name := liveMigrationDiskSourceName(input.Handoff.ID)
	var record liveMigrationDiskSourceRecord
	err := readPrivateJobRecord(journal, name, &record)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Source != input || !record.Confirmed {
		return cluster.ErrOwnershipConflict
	}
	disk := record.mirror()
	switch record.SealState {
	case "", liveMigrationDiskSealing:
		if err := verifyQEMUMigrationBarrier(monitor); err != nil {
			return err
		}
		recordIntent := func() error {
			record.SealState = liveMigrationDiskSealing
			return savePrivateJobRecord(journal, name, record, true)
		}
		if err := disk.drainPausedMirror(ctx, monitor, record.SealState == liveMigrationDiskSealing, recordIntent); err != nil {
			return err
		}
		record.SealState = liveMigrationDiskSealed
		if err := savePrivateJobRecord(journal, name, record, true); err != nil {
			return err
		}
	case liveMigrationDiskSealed:
		if err := SyncDefinitions(journal); err != nil {
			return err
		}
	default:
		return cluster.ErrOwnershipConflict
	}
	if err := disk.verifyAttached(monitor); err != nil {
		return err
	}
	job := systemDiskMirror{Job: disk.operation}
	active, present, err := job.findJob(monitor)
	if err != nil {
		return err
	}
	if present && (active.Status != "concluded" || active.Error != "") {
		return ErrLiveMigrationTransferFailed
	}
	return disk.removeCancelledMirror(monitor, present)
}
