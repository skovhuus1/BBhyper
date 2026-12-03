//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHAFencingGate(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	store, _, _, _, config, _ := newOwnershipTestClusterWithObserver(t, binary)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(141)}
	source := NodeBoot{NodeID: fixtureID(142), BootID: fixtureID(143)}
	first := NodeBoot{NodeID: fixtureID(144), BootID: fixtureID(145)}
	second := NodeBoot{NodeID: fixtureID(146), BootID: fixtureID(147)}
	previous, err := store.Bootstrap(ctx, vm, source)
	check(err)
	client, err := newQuorumClient(config)
	check(err)
	defer client.Close()
	publish := func(boot NodeBoot) clientv3.LeaseID {
		t.Helper()
		lease, err := client.Grant(ctx, 90)
		check(err)
		_, err = client.Put(ctx, hostPresenceKey(vm.ClusterID, boot.NodeID),
			string(quorumFixtureJSON(t, boot)), clientv3.WithLease(lease.ID))
		check(err)
		return lease.ID
	}
	revoke := func(lease clientv3.LeaseID) {
		t.Helper()
		_, err := client.Revoke(ctx, lease)
		check(err)
	}
	sourceLease := publish(source)
	publish(first)
	publish(second)
	plan := HAPlan{Source: previous, DefinitionRevision: strings.Repeat("a", 64),
		Volume: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, DiskBytes: 1 << 30,
		Destinations: []string{first.NodeID, second.NodeID}}
	policy, err := store.changeHAProtection(ctx, HAProtectionChange{
		VM: vm, OperationID: fixtureID(148), Plan: &plan,
	})
	check(err)
	moves := []Handoff{
		{ID: fixtureID(149), Previous: previous, Destination: first, HAApproval: policy.OperationID},
		{ID: fixtureID(150), Previous: previous, Destination: second, HAApproval: policy.OperationID},
	}
	called := 0
	fencer := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		called++
		return FenceProof{Handoff: move, Evidence: "disposable source isolated"}, nil
	})
	if _, err := store.Transfer(ctx, moves[0], fencer); !errors.Is(err, ErrHAHandoffBlocked) || called != 0 {
		t.Fatalf("unreserved HA transfer reached fencing: %v, calls=%d", err, called)
	}
	if err := store.reserveHAHandoff(ctx, moves[0]); !errors.Is(err, ErrHAHandoffBlocked) {
		t.Fatalf("source with an active lease was eligible: %v", err)
	}
	revoke(sourceLease)
	stale := moves[0]
	stale.HAApproval = fixtureID(151)
	if err := store.reserveHAHandoff(ctx, stale); !errors.Is(err, ErrHAProtectionConflict) {
		t.Fatalf("stale policy was eligible: %v", err)
	}
	stale = moves[0]
	stale.Destination.BootID = fixtureID(152)
	if err := store.reserveHAHandoff(ctx, stale); !errors.Is(err, ErrHADestinationUnconfirmed) {
		t.Fatalf("stale destination boot was eligible: %v", err)
	}

	start := make(chan struct{})
	results := make(chan error, len(moves))
	for _, move := range moves {
		go func() {
			<-start
			results <- store.reserveHAHandoff(ctx, move)
		}()
	}
	close(start)
	successes := 0
	for range moves {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, ErrHAHandoffBlocked), errors.Is(err, ErrOwnershipConflict):
		default:
			t.Fatal(err)
		}
	}
	pending, err := store.Observe(ctx, vm)
	check(err)
	if successes != 1 || pending.Pending == nil || pending.Claim != previous || pending.Fenced != nil {
		t.Fatalf("the competing reservations did not retain one previous owner: %+v, successes=%d", pending, successes)
	}
	winner := *pending.Pending
	check(store.reserveHAHandoff(ctx, winner))
	restartedSource := source
	restartedSource.BootID = fixtureID(153)
	restartedSourceLease := publish(restartedSource)
	redfish := &redfishFencer{store: store}
	if err := redfish.authorize(ctx, winner); !errors.Is(err, ErrHAHandoffBlocked) {
		t.Fatalf("the physical fencing guard accepted a restarted source: %v", err)
	}
	if _, err := store.Transfer(ctx, winner, fencer); !errors.Is(err, ErrHAHandoffBlocked) || called != 0 {
		t.Fatalf("a restarted source reached fencing: %v, calls=%d", err, called)
	}
	revoke(restartedSourceLease)

	lostDestination := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		restarted := move.Destination
		restarted.BootID = fixtureID(154)
		publish(restarted)
		return FenceProof{Handoff: move, Evidence: "disposable source isolated before destination restart"}, nil
	})
	if _, err := store.Transfer(ctx, winner, lostDestination); !errors.Is(err, ErrHADestinationUnconfirmed) {
		t.Fatalf("the fenced VM was assigned to a stale boot: %v", err)
	}
	stillPending, err := store.Observe(ctx, vm)
	check(err)
	if stillPending.Claim != previous || stillPending.Pending == nil || *stillPending.Pending != winner || stillPending.Fenced != nil {
		t.Fatalf("the rejected final commit changed ownership: %+v", stillPending)
	}

	publish(winner.Destination)
	claim, err := store.Transfer(ctx, winner, fencer)
	check(err)
	if claim != winner.nextClaim() || called != 1 {
		t.Fatalf("unexpected completed handoff: %+v, calls=%d", claim, called)
	}
	replay, err := store.Transfer(ctx, winner, fencer)
	check(err)
	if replay != claim || called != 1 {
		t.Fatalf("a completed replay performed another fence: %+v, calls=%d", replay, called)
	}
	check(store.Authorize(ctx, claim))
	if err := store.Authorize(ctx, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the previous owner was admitted after handoff: %v", err)
	}
	t.Log("quorum admitted one destination and rejected a renewed source lease and the destination reboot before committing ownership")
}
