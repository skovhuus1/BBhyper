//go:build linux

package compute

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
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
	return startLiveMigrationPeerStream(ctx, receiver.plan, stream)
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
	return startLiveMigrationPeerStream(ctx, plan, stream)
}

func startLiveMigrationPeerStream(ctx context.Context, plan LiveMigrationPeerPlan, stream *os.File) error {
	input := plan.Stream
	if !input.Local.usesReservedDisk() && !input.Peer.usesReservedDisk() {
		return StartLiveMigrationStream(ctx, input, stream)
	}
	if !plan.ValidDiskTransport() {
		return cluster.ErrLiveMigrationNotReady
	}
	return withAuthorizedLiveMigrationTLSEndpoint(ctx, input.Local, input.Receiving, func(socket, unit string, sourcePID int32) error {
		return startLiveMigrationStream(ctx, input, stream, liveMigrationRuntimeDirectory, liveMigrationKeyDirectory, socket, unit, sourcePID,
			func(monitor *qmp) error { return verifyLiveMigrationDiskBeforeMemory(monitor, plan) })
	})
}

func authorizeLiveMigrationPeer(ctx context.Context, plan LiveMigrationPeerPlan) error {
	if !plan.Valid() {
		return ErrLiveMigrationPeer
	}
	input := plan.Stream
	if (input.Local.usesReservedDisk() || input.Peer.usesReservedDisk()) && !plan.ValidDiskTransport() {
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
		return withCertifiedMigrationMonitor(ctx, input, liveMigrationKeyDirectory, socket, unitName, sourcePID,
			func(_ context.Context, monitor *qmp, _ *unix.Ucred, _ *LiveMigrationTLSIdentity, _ LiveMigrationTLSRequest) error {
				if err := verifyLiveMigrationDiskBeforeMemory(monitor, plan); err != nil {
					return err
				}
				_, err := monitor.prepareMigrationStream(input.Receiving)
				if errors.Is(err, errMigrationMonitorState) {
					return cluster.ErrLiveMigrationNotReady
				}
				return err
			})
	})
}
