//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

// FinalizeLiveMigrationDisk confirms the exact receiving process, closes its
// disk export and flushes the zvol. The guest remains paused until activation.
func FinalizeLiveMigrationDisk(ctx context.Context, plan LiveMigrationPeerPlan) (LiveMigrationDiskFinalization, error) {
	var proof LiveMigrationDiskFinalization
	input := plan.Stream
	if !input.Receiving || !plan.ValidDiskTransport() {
		return proof, ErrLiveMigrationPeer
	}
	err := withLiveMigrationTLSEndpointAuthority(ctx, input.Local, true, cluster.ConfirmHostLiveMigrationDestinationCutover,
		func(socket, unit string, _ int32) error {
			return withCertifiedMigrationMonitor(ctx, input, liveMigrationKeyDirectory, socket, unit, 0,
				func(probe context.Context, monitor *qmp, _ *unix.Ucred, identity *LiveMigrationTLSIdentity, _ LiveMigrationTLSRequest) error {
					var offer liveMigrationDiskOfferRecord
					if err := readPrivateJobRecord(liveMigrationKeyDirectory, liveMigrationDiskOfferName(input.Local.Handoff.ID), &offer); err != nil {
						return err
					}
					if !offer.Confirmed || !offer.Offer.ValidFor(plan) {
						return cluster.ErrOwnershipConflict
					}
					reserved, err := readLiveMigrationReceiverReservation(input.Local)
					if err != nil {
						return err
					}
					disk, err := reserved.receiverDisk(monitor)
					if err != nil {
						return err
					}
					proof, err = disk.finalizeReceiver(monitor, DefinitionsDir,
						LiveMigrationDiskFinalization{Destination: input.Local, Binding: offer.Offer.Binding},
						func() error {
							device, err := reserved.storage().OpenDevice(probe, reserved.VolumeGUID)
							if err != nil {
								return err
							}
							return errors.Join(device.Sync(), device.Close())
						}, identity.SignDiskFinalization)
					if err == nil && !proof.ValidFor(plan) {
						return cluster.ErrOwnershipConflict
					}
					return err
				})
		})
	return proof, err
}

func liveMigrationDiskFinalizationName(operation string) string {
	return ".live-disk-destination-" + operation + ".json"
}

func (d liveMigrationDisk) finalizeReceiver(monitor *qmp, journal string, expected LiveMigrationDiskFinalization,
	flush func() error, sign func(LiveMigrationDiskFinalization) (LiveMigrationDiskFinalization, error),
) (LiveMigrationDiskFinalization, error) {
	var proof LiveMigrationDiskFinalization
	if !expected.Destination.Valid() || expected.Destination.Handoff.ID != d.operation ||
		expected.Destination.DestinationDisk.VolumeGUID != d.disk.Volume || len(expected.Signature) != 0 {
		return proof, cluster.ErrOwnershipConflict
	}
	if err := verifyPausedLiveMigrationReceiver(monitor, d.operation); err != nil {
		return proof, err
	}
	name := liveMigrationDiskFinalizationName(d.operation)
	err := readPrivateJobRecord(journal, name, &proof)
	switch {
	case err == nil:
		if proof.Destination != expected.Destination || proof.Binding != expected.Binding {
			return LiveMigrationDiskFinalization{}, cluster.ErrOwnershipConflict
		}
		if len(proof.Signature) > 0 {
			if exported, err := d.exported(monitor); err != nil || exported {
				return LiveMigrationDiskFinalization{}, errors.Join(errLiveMigrationDisk, err)
			}
			return proof, SyncDefinitions(journal)
		}
	case errors.Is(err, os.ErrNotExist):
		if exported, err := d.exported(monitor); err != nil || !exported {
			return LiveMigrationDiskFinalization{}, errors.Join(errLiveMigrationDisk, err)
		}
		if err := writePrivateJobRecord(journal, name, expected); err != nil {
			return LiveMigrationDiskFinalization{}, err
		}
	default:
		return LiveMigrationDiskFinalization{}, err
	}
	if err := d.stopExport(monitor); err != nil {
		return LiveMigrationDiskFinalization{}, err
	}
	if err := flush(); err != nil {
		return LiveMigrationDiskFinalization{}, err
	}
	proof, err = sign(expected)
	if err != nil {
		return LiveMigrationDiskFinalization{}, err
	}
	if err := savePrivateJobRecord(journal, name, proof, true); err != nil {
		return LiveMigrationDiskFinalization{}, err
	}
	return proof, nil
}

func verifyPausedLiveMigrationReceiver(monitor *qmp, operation string) error {
	var runtime Status
	var migration struct {
		Status string `json:"status"`
	}
	if err := monitor.call("query-status", &runtime); err != nil {
		return err
	}
	if err := monitor.call("query-migrate", &migration); err != nil {
		return err
	}
	if migration.Status == "failed" || migration.Status == "cancelled" {
		return ErrLiveMigrationTransferFailed
	}
	if migration.Status != "completed" {
		return cluster.ErrLiveMigrationNotReady
	}
	identity, err := qemuMigrationTLSIdentity(monitor)
	if err != nil {
		return err
	}
	if identity != liveMigrationTLSPrefix+operation ||
		runtime.Running || (runtime.State != "paused" && runtime.State != "prelaunch") {
		return ErrLiveMigrationDestination
	}
	return nil
}
