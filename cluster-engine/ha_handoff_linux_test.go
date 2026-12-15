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
	unapproved := moves[0]
	unapproved.HAPlacement, unapproved.HAAutomatic = true, true
	if err := store.reserveHAHandoff(ctx, unapproved); !errors.Is(err, ErrHAProtectionConflict) {
		t.Fatalf("quorum admitted automatic fencing without policy consent: %v", err)
	}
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
	observePending := func(want Handoff, boot NodeBoot, sourcePresent bool) {
		t.Helper()
		snapshot, err := store.observeHAOutages(ctx, vm.ClusterID)
		check(err)
		if len(snapshot.Outages) != 0 || len(snapshot.PendingHandoffs) != 1 {
			t.Fatalf("the reserved VM appeared as a new outage or the reservation was lost: %+v", snapshot)
		}
		item := snapshot.PendingHandoffs[0]
		var present NodeBoot
		if item.DestinationBoot != nil {
			present = *item.DestinationBoot
		}
		if item.Handoff != want || item.SourcePresent != sourcePresent || present != boot {
			t.Fatalf("unexpected boot or source state in pending handoff: %+v", item)
		}
	}
	observePending(winner, winner.Destination, false)
	check(store.reserveHAHandoff(ctx, winner))
	restartedSource := source
	restartedSource.BootID = fixtureID(153)
	restartedSourceLease := publish(restartedSource)
	observePending(winner, winner.Destination, true)
	redfish := &redfishFencer{store: store}
	if err := redfish.authorize(ctx, winner); !errors.Is(err, ErrHAHandoffBlocked) {
		t.Fatalf("the physical fencing guard accepted a restarted source: %v", err)
	}
	if _, err := store.Transfer(ctx, winner, fencer); !errors.Is(err, ErrHAHandoffBlocked) || called != 0 {
		t.Fatalf("a restarted source reached fencing: %v, calls=%d", err, called)
	}
	revoke(restartedSourceLease)
	// A source that reappears during the remote call invalidates even a
	// well-formed response. Admission alone cannot authorize the final write.
	var returned clientv3.LeaseID
	returningSource := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		returned = publish(restartedSource)
		return FenceProof{Handoff: move, Evidence: "response from before source reboot"}, nil
	})
	if _, err := store.Transfer(ctx, winner, returningSource); !errors.Is(err, ErrHAHandoffBlocked) || returned == clientv3.NoLease {
		t.Fatalf("source returned during fencing: %v", err)
	}
	observePending(winner, winner.Destination, true)
	revoke(returned)
	// Multiple retries after a controller timeout must leave the same owner.
	// Even a proof returned alongside the error is not confirmation.
	timedOut := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		return FenceProof{Handoff: move, Evidence: "partial reply"}, context.DeadlineExceeded
	})
	failures := make(chan error, 6)
	for range cap(failures) {
		go func() {
			_, err := store.Transfer(ctx, winner, timedOut)
			failures <- err
		}()
	}
	for range cap(failures) {
		if err := <-failures; !errors.Is(err, ErrFencingUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("uncertain isolation did not stop takeover: %v", err)
		}
	}
	unchanged, err := store.Observe(ctx, vm)
	check(err)
	if unchanged.Claim != previous || unchanged.Pending == nil || *unchanged.Pending != winner || unchanged.Fenced != nil {
		t.Fatal("uncertain fencing changed ownership")
	}
	_, err = client.Delete(ctx, hostPresenceKey(vm.ClusterID, winner.Destination.NodeID))
	check(err)
	observePending(winner, NodeBoot{}, false)
	publish(winner.Destination)

	restarted := winner
	restarted.Destination.BootID = fixtureID(154)
	lostDestination := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		publish(restarted.Destination)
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

	observePending(winner, restarted.Destination, false)
	wrong := restarted
	wrong.ID = fixtureID(155)
	if err := store.reserveHAHandoff(ctx, wrong); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a new operation replaced the pending handoff: %v", err)
	}
	wrong = restarted
	for _, move := range moves {
		if move.Destination.NodeID != winner.Destination.NodeID {
			wrong.Destination = move.Destination
		}
	}
	if err := store.reserveHAHandoff(ctx, wrong); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("another approved host replaced the pending handoff: %v", err)
	}
	newSourceLease := publish(restartedSource)
	if err := store.reserveHAHandoff(ctx, restarted); !errors.Is(err, ErrHAHandoffBlocked) {
		t.Fatalf("the new destination boot ignored a returned source: %v", err)
	}
	revoke(newSourceLease)
	check(store.reserveHAHandoff(ctx, restarted))
	observePending(restarted, restarted.Destination, false)
	if _, err := store.Transfer(ctx, winner, fencer); !errors.Is(err, ErrOwnershipConflict) || called != 0 {
		t.Fatalf("the old destination still reached fencing: %v, calls=%d", err, called)
	}
	if err := store.confirmHAStart(ctx, restarted, nil); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("quorum recorded a guest start before confirmed fencing: %v", err)
	}
	claim, err := store.Transfer(ctx, restarted, fencer)
	check(err)
	if claim != restarted.nextClaim() || called != 1 {
		t.Fatalf("unexpected completed handoff: %+v, calls=%d", claim, called)
	}
	snapshot, err := store.observeHAOutages(ctx, vm.ClusterID)
	check(err)
	if len(snapshot.Outages) != 0 || len(snapshot.PendingHandoffs) != 0 || len(snapshot.PendingActivations) != 1 ||
		snapshot.PendingActivations[0] != (HAPendingActivation{Handoff: restarted, DefinitionRevision: plan.DefinitionRevision, DestinationPresent: true}) {
		t.Fatalf("the fenced VM awaiting startup was not available to the worker: %+v", snapshot)
	}
	unrelated, err := store.observeHADestination(ctx, vm.ClusterID, fixtureID(158))
	check(err)
	if len(unrelated.PendingActivations) != 0 {
		t.Fatalf("the worker received an activation from outside its destination scope: %+v", unrelated)
	}
	disable := HAProtectionChange{VM: vm, OperationID: fixtureID(157), ExpectedGeneration: policy.Generation}
	if _, err := store.changeHAProtection(ctx, disable); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("the HA approval was removed before activation: %v", err)
	}
	newBoot := restarted
	newBoot.Destination.BootID = fixtureID(156)
	publish(newBoot.Destination)
	if err := store.reserveHAHandoff(ctx, newBoot); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("an already assigned writer was rebound without fencing: %v", err)
	}
	replay, err := store.Transfer(ctx, restarted, fencer)
	check(err)
	if replay != claim || called != 1 {
		t.Fatalf("a completed replay performed another fence: %+v, calls=%d", replay, called)
	}
	snapshot, err = store.observeHAOutages(ctx, vm.ClusterID)
	check(err)
	if len(snapshot.PendingActivations) != 1 || snapshot.PendingActivations[0].DestinationPresent {
		t.Fatalf("the observed new boot was offered another boot's VM activation: %+v", snapshot)
	}
	if err := store.confirmHAStart(ctx, newBoot, nil); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the new boot completed another boot's activation: %v", err)
	}
	publish(restarted.Destination)
	check(store.confirmHAStart(ctx, restarted, nil))
	confirmed, firstRevision, err := store.read(ctx, vm)
	check(err)
	check(store.confirmHAStart(ctx, restarted, nil))
	_, repeatRevision, err := store.read(ctx, vm)
	check(err)
	if !confirmed.HAStartConfirmed || firstRevision != repeatRevision {
		t.Fatalf("activation confirmation was lost or replayed: %+v, %d -> %d", confirmed, firstRevision, repeatRevision)
	}
	page, err := store.readHAEventPage(ctx, vm.ClusterID, restarted.Destination.NodeID, HAEventCursor{})
	check(err)
	if len(page.Entries) != 1 || page.Entries[0].Event.Handoff != restarted || page.Entries[0].Revision != firstRevision {
		t.Fatalf("confirmation and journal were not committed once in the same revision: %+v", page)
	}
	next, err := store.readHAEventPage(ctx, vm.ClusterID, restarted.Destination.NodeID, page.Next)
	check(err)
	if len(next.Entries) != 0 {
		t.Fatalf("confirmation replay was returned as a new event: %+v", next)
	}
	foreign, err := store.readHAEventPage(ctx, vm.ClusterID, fixtureID(158), HAEventCursor{})
	check(err)
	if len(foreign.Entries) != 0 {
		t.Fatalf("another destination's journal returned a fenced VM: %+v", foreign)
	}
	snapshot, err = store.observeHAOutages(ctx, vm.ClusterID)
	check(err)
	if len(snapshot.PendingActivations) != 0 {
		t.Fatalf("a confirmed start remained eligible for restart: %+v", snapshot)
	}
	_, err = store.changeHAProtection(ctx, disable)
	check(err)
	check(store.Authorize(ctx, claim))
	if err := store.Authorize(ctx, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the previous owner was admitted after handoff: %v", err)
	}
	t.Log("quorum admitted one destination, safely resumed its reservation on a new boot and refused to reassign an already committed writer")
}
