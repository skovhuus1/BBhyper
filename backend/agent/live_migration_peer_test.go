package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type migrationPeerTestFixture struct {
	source          *LiveMigrationPeerOperations
	destination     *LiveMigrationPeerOperations
	listenerStarted chan struct{}
	releaseListener chan struct{}
	connectStarted  chan struct{}
	releaseConnect  chan struct{}
	attached        chan struct{}
	listenCalls     atomic.Int32
	connectCalls    atomic.Int32
}

type migrationPeerTestReceiver struct {
	offer    compute.LiveMigrationPeerOffer
	attached <-chan struct{}
	closed   chan<- struct{}
}

func (receiver migrationPeerTestReceiver) Offer() compute.LiveMigrationPeerOffer {
	return receiver.offer
}

func (receiver migrationPeerTestReceiver) Attach(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-receiver.attached:
		return nil
	}
}

func (receiver migrationPeerTestReceiver) Close() error {
	if receiver.closed != nil {
		close(receiver.closed)
	}
	return nil
}

func newMigrationPeerTestFixture(t *testing.T) *migrationPeerTestFixture {
	t.Helper()
	fixture := &migrationPeerTestFixture{source: NewLiveMigrationPeerOperations(t.Context()), destination: NewLiveMigrationPeerOperations(t.Context()),
		listenerStarted: make(chan struct{}), releaseListener: make(chan struct{}),
		connectStarted: make(chan struct{}), releaseConnect: make(chan struct{}), attached: make(chan struct{})}
	fixture.destination.listen = func(ctx context.Context, plan compute.LiveMigrationPeerPlan) (liveMigrationReceiver, error) {
		if fixture.listenCalls.Add(1) != 1 {
			t.Error("destination listened more than once for the same offer")
			return nil, compute.ErrLiveMigrationPeer
		}
		close(fixture.listenerStarted)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-fixture.releaseListener:
		}
		offer := compute.LiveMigrationPeerOffer{
			Address: netip.AddrPortFrom(plan.Destination, 9423), Binding: plan.Binding(), ExpiresAt: time.Now().UTC().Add(time.Minute),
			Admission: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{22}, 32)),
		}
		return migrationPeerTestReceiver{offer: offer, attached: fixture.attached}, nil
	}
	fixture.source.connect = func(ctx context.Context, plan compute.LiveMigrationPeerPlan, offer compute.LiveMigrationPeerOffer) error {
		if fixture.connectCalls.Add(1) != 1 || !offer.ValidFor(plan) {
			t.Error("source received a duplicate or changed connection")
			return compute.ErrLiveMigrationPeer
		}
		close(fixture.connectStarted)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-fixture.releaseConnect:
		}
		close(fixture.attached)
		return nil
	}
	return fixture
}

func testLiveMigrationPeerAPI(t *testing.T, fixture *migrationPeerTestFixture, sourceClient, destinationClient, anonymous *Client,
	from, to compute.LiveMigrationTLSRequest,
) (compute.LiveMigrationPeerPlan, compute.LiveMigrationPeerPlan) {
	t.Helper()
	ctx := t.Context()
	sourceID, destinationID := from.VM.Handoff.Previous.Owner.NodeID, to.VM.Handoff.Destination.NodeID
	sourceTLS, destinationTLS, err := compute.SignLiveMigrationTLS(from, to)
	if err != nil {
		t.Fatalf("public requests did not form an authorized pair: %v", err)
	}
	source := compute.LiveMigrationPeerPlan{Source: netip.MustParseAddr("192.0.2.10"), Destination: netip.MustParseAddr("192.0.2.20"),
		Stream: compute.LiveMigrationStream{Local: from.VM, Peer: to.VM, TLS: sourceTLS, PeerCertificate: destinationTLS.Certificate}}
	destination := source
	destination.Stream = compute.LiveMigrationStream{Local: to.VM, Peer: from.VM, Receiving: true,
		TLS: destinationTLS, PeerCertificate: sourceTLS.Certificate}
	if _, err := anonymous.LiveMigrationPeerStatus(ctx, sourceID, source); err == nil {
		t.Fatal("an unauthenticated caller read migration peer status")
	}
	var denied VMError
	var response compute.LiveMigrationPeerOffer
	path := liveMigrationPath + from.VM.Handoff.ID + "/peer-offer"
	if err := sourceClient.jsonOperation(ctx, sourceID, path, destination, &response); !errors.As(err, &denied) || denied.Code != "invalid_live_migration" {
		t.Fatalf("the source opened a destination offer: %v", err)
	}
	if _, err := destinationClient.LiveMigrationPeerStatus(ctx, destinationID, destination); !errors.As(err, &denied) || denied.Code != "live_migration_peer_unknown" {
		t.Fatalf("an unregistered destination reported a known peer: %v", err)
	}
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan error, 1)
	go func() {
		_, err := destinationClient.OfferLiveMigrationPeer(request, destinationID, destination)
		stopped <- err
	}()
	awaitMigrationPeerTest(t, fixture.listenerStarted)
	cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected a lost offer response: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the controller request did not return")
	}
	close(fixture.releaseListener)
	offer, err := destinationClient.OfferLiveMigrationPeer(ctx, destinationID, destination)
	if err != nil || !offer.ValidFor(source) {
		t.Fatalf("could not recover the same destination offer: %v", err)
	}
	if replay, err := destinationClient.OfferLiveMigrationPeer(ctx, destinationID, destination); err != nil || replay != offer {
		t.Fatalf("replay returned another offer: %v", err)
	}
	input := LiveMigrationPeerConnection{Plan: source, Offer: offer}
	if status, err := sourceClient.ConnectLiveMigrationPeer(ctx, sourceID, input); err != nil || status.State != LiveMigrationPeerWaiting {
		t.Fatalf("source did not queue its single connection: %v, %v", status.State, err)
	}
	awaitMigrationPeerTest(t, fixture.connectStarted)
	if status, err := sourceClient.ConnectLiveMigrationPeer(ctx, sourceID, input); err != nil || status.State != LiveMigrationPeerWaiting {
		t.Fatalf("retry did not return the in-flight connection: %v, %v", status.State, err)
	}
	changed := input
	changed.Offer.Address = netip.AddrPortFrom(offer.Address.Addr(), offer.Address.Port()+1)
	if _, err := sourceClient.ConnectLiveMigrationPeer(ctx, sourceID, changed); !errors.As(err, &denied) || denied.Code != "live_migration_ownership_conflict" {
		t.Fatalf("accepted a different offer for the same running job: %v", err)
	}
	wrong := source
	wrong.Source = netip.MustParseAddr("192.0.2.11")
	if _, err := sourceClient.LiveMigrationPeerStatus(ctx, sourceID, wrong); !errors.As(err, &denied) || denied.Code != "live_migration_ownership_conflict" {
		t.Fatalf("looked up a connection with a different migration plan: %v", err)
	}
	close(fixture.releaseConnect)
	assertMigrationPeerState(t, sourceClient, sourceID, source, LiveMigrationPeerAttached)
	assertMigrationPeerState(t, destinationClient, destinationID, destination, LiveMigrationPeerAttached)
	if status, err := sourceClient.ConnectLiveMigrationPeer(ctx, sourceID, input); err != nil || status.State != LiveMigrationPeerAttached {
		t.Fatalf("retry after attachment lost the existing result: %v, %v", status.State, err)
	}
	if fixture.listenCalls.Load() != 1 || fixture.connectCalls.Load() != 1 {
		t.Fatal("the controller retried a native network operation")
	}
	t.Run("retry setup and retire a waiting peer", func(t *testing.T) {
		peers := NewLiveMigrationPeerOperations(t.Context())
		closed := make(chan struct{})
		var attempts atomic.Int32
		peers.listen = func(context.Context, compute.LiveMigrationPeerPlan) (liveMigrationReceiver, error) {
			if attempts.Add(1) == 1 {
				return nil, cluster.ErrConsensusUnavailable
			}
			return migrationPeerTestReceiver{offer: offer, closed: closed}, nil
		}
		if _, err := peers.offer(t.Context(), destination); !errors.Is(err, cluster.ErrConsensusUnavailable) {
			t.Fatalf("initial setup did not report the lost quorum: %v", err)
		}
		if got, err := peers.offer(t.Context(), destination); err != nil || got != offer {
			t.Fatalf("setup did not recover before any offer was issued: %v", err)
		}
		peers.retire(destination.Stream.Local.Handoff, true)
		awaitMigrationPeerTest(t, closed)
		if status, err := peers.status(t.Context(), destination); err != nil || status.State != LiveMigrationPeerClosed {
			t.Fatalf("retired receiver did not stay closed: %v, %v", status.State, err)
		}
		if _, err := peers.offer(t.Context(), destination); !errors.As(err, &denied) || denied.Code != "live_migration_peer_closed" || attempts.Load() != 2 {
			t.Fatalf("a retry reopened the retired listener: %v", err)
		}
	})
	return source, destination
}

func awaitMigrationPeerTest(t *testing.T, ready <-chan struct{}) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("migration test operation did not start")
	}
}

func assertMigrationPeerState(t *testing.T, client *Client, agentID string, plan compute.LiveMigrationPeerPlan, state string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := client.LiveMigrationPeerStatus(ctx, agentID, plan)
		if err != nil {
			t.Fatal(err)
		}
		if status.State == state {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("wanted peer state %s, got %s", state, status.State)
		case <-ticker.C:
		}
	}
}
