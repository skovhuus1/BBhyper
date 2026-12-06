//go:build linux

package compute

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/cluster-engine"
)

// ListenLiveMigrationPeer opens the receiver only after the local authority
// confirms the reserved receiving invocation. The controller distributes the
// returned offer to the reserved source via its authenticated agent API.
func ListenLiveMigrationPeer(ctx context.Context, plan LiveMigrationPeerPlan) (*LiveMigrationReceiver, error) {
	if !plan.Stream.Receiving {
		return nil, ErrLiveMigrationPeer
	}
	if err := authorizeLiveMigrationPeer(ctx, plan); err != nil {
		return nil, err
	}
	return newLiveMigrationReceiver(ctx, plan)
}

func (receiver *LiveMigrationReceiver) Attach(ctx context.Context) error {
	stream, err := receiver.accept(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	return StartLiveMigrationStream(ctx, receiver.plan.Stream, stream)
}

func ConnectLiveMigrationPeer(ctx context.Context, plan LiveMigrationPeerPlan, offer LiveMigrationPeerOffer) error {
	if plan.Stream.Receiving || !offer.ValidFor(plan) {
		return ErrLiveMigrationPeer
	}
	if err := authorizeLiveMigrationPeer(ctx, plan); err != nil {
		return err
	}
	stream, err := dialLiveMigrationReceiver(ctx, plan, offer)
	if err != nil {
		return err
	}
	defer stream.Close()
	return StartLiveMigrationStream(ctx, plan.Stream, stream)
}

func authorizeLiveMigrationPeer(ctx context.Context, plan LiveMigrationPeerPlan) error {
	if !plan.Valid() {
		return ErrLiveMigrationPeer
	}
	input := plan.Stream
	if input.Local.usesReservedDisk() || input.Peer.usesReservedDisk() {
		return cluster.ErrLiveMigrationNotReady
	}
	if plan.Network.Valid() {
		endpoint := plan.Network.Source
		if input.Receiving {
			endpoint = plan.Network.Destination
		}
		if err := checkMigrationLink(ctx, endpoint); err != nil {
			return err
		}
	}
	return withAuthorizedLiveMigrationTLSEndpoint(ctx, input.Local, input.Receiving, func(socket, unitName string, sourcePID int32) error {
		unit, err := readLiveMigrationUnit(ctx, unitName)
		if err != nil {
			return err
		}
		if unit.state != "active" || unit.invocation != input.Local.Invocation || unit.pid <= 1 || !validLiveMigrationUnitGroup(unit.group, unitName) {
			return cluster.ErrOwnershipConflict
		}
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return withMonitor(probe, socket, func(monitor *qmp) error {
			pid, err := liveMigrationMonitorPID(monitor, unit.group)
			if err != nil {
				return err
			}
			if !input.Receiving && pid != sourcePID {
				return cluster.ErrOwnershipConflict
			}
			if err := checkLiveMigrationDirectory(liveMigrationKeyDirectory, 0700); err != nil {
				return err
			}
			identity, err := loadLiveMigrationTLSIdentity(liveMigrationKeyDirectory, input.Local, input.Receiving, pid)
			if err != nil {
				return err
			}
			own, err := identity.request.verifyCertificate(input.TLS)
			if err != nil || !identity.key.PublicKey.Equal(own.PublicKey) {
				return ErrLiveMigrationTLSIdentity
			}
			remote := LiveMigrationTLSRequest{VM: input.Peer, Receiving: !input.Receiving}
			if _, err := remote.verifyCertificate(LiveMigrationTLSCertificate{Authority: input.TLS.Authority, Certificate: input.PeerCertificate}); err != nil {
				return err
			}
			_, err = monitor.prepareMigrationStream(input.Receiving)
			if errors.Is(err, errMigrationMonitorState) {
				return cluster.ErrLiveMigrationNotReady
			}
			return err
		})
	})
}
