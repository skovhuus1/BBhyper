//go:build linux

package compute

import "context"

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
	return newLiveMigrationReceiver(plan)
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
	return withAuthorizedLiveMigrationTLSEndpoint(ctx, plan.Stream.Local, plan.Stream.Receiving,
		func(string, string, int32) error { return nil })
}
