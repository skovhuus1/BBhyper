//go:build linux

package compute

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/cluster-engine"
)

// OfferLiveMigrationDisk exposes the reserved receiver's volume on its
// dedicated migration interface. QEMU handles mutual TLS using the same
// invocation-bound trust as the memory transfer.
func OfferLiveMigrationDisk(ctx context.Context, plan LiveMigrationPeerPlan) (LiveMigrationDiskOffer, error) {
	input := plan.Stream
	var offer LiveMigrationDiskOffer
	if !input.Receiving || !plan.ValidDiskTransport() {
		return offer, ErrLiveMigrationPeer
	}
	endpoint := plan.Network.Destination
	if err := checkMigrationLink(ctx, endpoint); err != nil {
		return offer, err
	}
	err := withAuthorizedLiveMigrationTLSEndpoint(ctx, input.Local, true, func(socket, unitName string, _ int32) error {
		vm, err := Load(DefinitionsDir, input.Local.Handoff.Previous.VM.ID)
		if err != nil {
			return err
		}
		preparation := LiveMigrationPreparation{Handoff: input.Local.Handoff, DefinitionRevision: input.Local.DefinitionRevision}
		reserved, err := loadReservedMigrationDisk(DefinitionsDir, vm, preparation, input.Local.DestinationDisk)
		if err != nil {
			return err
		}
		unit, err := readLiveMigrationUnit(ctx, unitName)
		if err != nil {
			return err
		}
		if unit.state != "active" || unit.invocation != input.Local.Invocation || unit.pid <= 1 ||
			!validLiveMigrationUnitGroup(unit.group, unitName) {
			return cluster.ErrOwnershipConflict
		}
		if err := checkLiveMigrationDirectory(liveMigrationKeyDirectory, 0700); err != nil {
			return err
		}
		remote := LiveMigrationTLSRequest{VM: input.Peer}
		if _, err := remote.verifyCertificate(LiveMigrationTLSCertificate{Authority: input.TLS.Authority, Certificate: input.PeerCertificate}); err != nil {
			return err
		}
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return withMonitor(probe, socket, func(monitor *qmp) error {
			peer, err := liveMigrationMonitorPeer(monitor, unit.group)
			if err != nil {
				return err
			}
			identity, err := loadLiveMigrationTLSIdentity(liveMigrationKeyDirectory, input.Local, true, peer.Pid)
			if err != nil {
				return err
			}
			signed, err := identity.request.verifyCertificate(input.TLS)
			if err != nil || !identity.key.PublicKey.Equal(signed.PublicKey) {
				return ErrLiveMigrationTLSIdentity
			}
			medium, err := qmpSystemDisk(monitor)
			if err != nil {
				return err
			}
			disk := liveMigrationDisk{operation: input.Local.Handoff.ID, size: reserved.SizeBytes,
				disk: mirrorDisk{Node: medium.Name, Set: zfsSystemDiskFDSet, Volume: reserved.VolumeGUID}}
			offer, err = disk.offerExport(probe, monitor, liveMigrationKeyDirectory, endpoint.Address, endpoint.Interface,
				plan.Binding(), func(listener *os.File) error {
					return withLiveMigrationQEMUCredentials(liveMigrationRuntimeDirectory, identity, input.TLS, peer,
						func(path string) error { return disk.startExport(monitor, listener, path) })
				})
			return err
		})
	})
	return offer, err
}

func liveMigrationDiskOfferName(operation string) string {
	return ".disk-offer-" + operation + ".json"
}

type liveMigrationDiskOfferRecord struct {
	Offer     LiveMigrationDiskOffer
	Confirmed bool
}

// Persist the address before handing the listener to QEMU. If the reply is
// lost, the same receiver can confirm the export and return the same port.
func (d liveMigrationDisk) offerExport(ctx context.Context, monitor *qmp, journal string, address netip.Addr, device, binding string,
	start func(*os.File) error,
) (LiveMigrationDiskOffer, error) {
	var offer LiveMigrationDiskOffer
	if !ValidID(d.operation) {
		return offer, errLiveMigrationDisk
	}
	var status Status
	if err := monitor.call("query-status", &status); err != nil {
		return offer, err
	}
	if status.Running || status.State != "inmigrate" {
		return offer, errLiveMigrationDisk
	}
	exported, err := d.exported(monitor)
	if err != nil {
		return offer, err
	}
	name := liveMigrationDiskOfferName(d.operation)
	var record liveMigrationDiskOfferRecord
	err = readPrivateJobRecord(journal, name, &record)
	saved := err == nil
	if saved {
		offer = record.Offer
		if offer.Address.Addr() != address || offer.Address.Port() == 0 || offer.Binding != binding {
			return LiveMigrationDiskOffer{}, errLiveMigrationDisk
		}
		if exported {
			return confirmLiveMigrationDiskOffer(journal, name, record)
		}
		if record.Confirmed {
			return LiveMigrationDiskOffer{}, errLiveMigrationDisk
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return LiveMigrationDiskOffer{}, err
	} else if exported {
		return LiveMigrationDiskOffer{}, errLiveMigrationDisk
	}
	config := net.ListenConfig{Control: migrationSocketControl(device)}
	listener, err := config.Listen(ctx, "tcp", netip.AddrPortFrom(address, offer.Address.Port()).String())
	if err != nil {
		return LiveMigrationDiskOffer{}, err
	}
	defer listener.Close()
	tcp := listener.(*net.TCPListener)
	file, err := tcp.File()
	if err != nil {
		return LiveMigrationDiskOffer{}, err
	}
	defer file.Close()
	if !saved {
		offer = LiveMigrationDiskOffer{Address: netip.AddrPortFrom(address, uint16(tcp.Addr().(*net.TCPAddr).Port)), Binding: binding}
		record.Offer = offer
		if err := writePrivateJobRecord(journal, name, record); err != nil {
			return LiveMigrationDiskOffer{}, err
		}
	}
	if err := start(file); err != nil {
		return LiveMigrationDiskOffer{}, err
	}
	if exported, err = d.exported(monitor); err != nil || !exported {
		return LiveMigrationDiskOffer{}, errors.Join(errLiveMigrationDisk, err)
	}
	return confirmLiveMigrationDiskOffer(journal, name, record)
}

func confirmLiveMigrationDiskOffer(journal, name string, record liveMigrationDiskOfferRecord) (LiveMigrationDiskOffer, error) {
	if record.Confirmed {
		return record.Offer, SyncDefinitions(journal)
	}
	record.Confirmed = true
	if err := savePrivateJobRecord(journal, name, record, true); err != nil {
		return LiveMigrationDiskOffer{}, err
	}
	return record.Offer, nil
}

func clearLiveMigrationDiskOffer(operation string) error {
	if !ValidID(operation) {
		return cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationDirectory(liveMigrationKeyDirectory, 0700); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	path := filepath.Join(liveMigrationKeyDirectory, liveMigrationDiskOfferName(operation))
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncDefinitions(liveMigrationKeyDirectory)
}
