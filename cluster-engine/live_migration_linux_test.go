//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestNativeLiveMigrationOwnership(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires three disposable etcd voters")
	}
	store, _, relays, authority, config := newOwnershipTestCluster(t, binary)
	ctx := t.Context()
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(22)}
	source := NodeBoot{NodeID: fixtureID(23), BootID: fixtureID(24)}
	destination := NodeBoot{NodeID: fixtureID(25), BootID: fixtureID(26)}
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	publishTestLiveMigrationPresence(t, ctx, admin, vm.ClusterID, source)
	publishTestLiveMigrationPresence(t, ctx, admin, vm.ClusterID, destination)
	claim, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	first := Handoff{ID: fixtureID(27), Previous: claim, Destination: destination, LiveMigration: true}
	unexpectedFence := testFencer(func(context.Context, Handoff) (FenceProof, error) {
		t.Fatal("the operation called the fence before enrolment and cutover were confirmed")
		return FenceProof{}, nil
	})
	other := first
	other.ID = fixtureID(28)
	rebooted := first
	rebooted.Destination.BootID = fixtureID(29)
	if err := store.ReserveLiveMigration(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveLiveMigration(ctx, first); err != nil {
		t.Fatalf("reserve replay: %v", err)
	}
	if authority != "" {
		if err := ConfirmHostLiveMigrationCutover(ctx, authority, source, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the source received permission before cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationSourceReadiness(ctx, authority, source, first); err != nil {
			t.Fatalf("the reserved source could not check readiness: %v", err)
		}
		if err := ConfirmHostLiveMigrationSourceReadiness(ctx, authority, destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the receiver could check readiness as the source: %v", err)
		}
		if err := ConfirmHostLiveMigrationPreparation(ctx, authority, destination, first); err != nil {
			t.Fatalf("the exact reserved destination could not prepare QEMU: %v", err)
		}
		if err := ConfirmHostLiveMigrationDestinationCutover(ctx, authority, destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the receiver could finalize before quorum sealed cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationPreparation(ctx, authority, rebooted.Destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the reservation could be inherited by a new destination boot: %v", err)
		}
		if err := ConfirmHostLiveMigrationCancellation(ctx, authority, destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the reserved receiver could be discarded before blocking cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationSourceCancellation(ctx, authority, source, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the source could cancel before blocking cutover: %v", err)
		}
	}
	if err := store.ReserveLiveMigration(ctx, other); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("competing operation reservation: %v", err)
	}
	neverReserved := first
	neverReserved.ID = fixtureID(33)
	if err := store.BeginLiveMigrationCancellation(ctx, neverReserved); err != nil {
		t.Fatalf("could not block a late reserve operation: %v", err)
	}
	if err := store.CancelLiveMigration(ctx, neverReserved, nil, nil); err != nil {
		t.Fatalf("canceling an unreserved operation required unrelated host cleanup: %v", err)
	}
	if err := store.ReserveLiveMigration(ctx, neverReserved); !errors.Is(err, ErrLiveMigrationCancelled) {
		t.Fatalf("late reservation ignored the cancellation record: %v", err)
	}
	if err := store.ReserveLiveMigration(ctx, first); err != nil {
		t.Fatalf("cancellation touched a different pending migration: %v", err)
	}
	if err := store.ReserveLiveMigration(ctx, rebooted); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("reservation reused on a different destination boot: %v", err)
	}
	if _, err := store.CommitLiveMigration(ctx, first, unexpectedFence); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("commit before sealing: %v", err)
	}
	if _, err := store.Transfer(ctx, first, unexpectedFence); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("ordinary transfer tried to fence a live migration: %v", err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("reserved migration allowed a fresh source start: %v", err)
	}
	if err := store.Authorize(ctx, first.nextClaim()); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("reserved migration authorized the destination: %v", err)
	}
	if err := store.CancelLiveMigration(ctx, first, nil, nil); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("cancel completed without locking out cutover: %v", err)
	}
	if err := store.BeginLiveMigrationCancellation(ctx, first); err != nil {
		t.Fatal(err)
	}
	if authority != "" {
		if err := ConfirmHostLiveMigrationSourceCancellation(ctx, authority, source, first); err != nil {
			t.Fatalf("the exact source could not cancel the migration: %v", err)
		}
		newSourceBoot := source
		newSourceBoot.BootID = fixtureID(32)
		if err := ConfirmHostLiveMigrationSourceCancellation(ctx, authority, newSourceBoot, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("a new source boot could cancel the old process: %v", err)
		}
		if err := ConfirmHostLiveMigrationCancellation(ctx, authority, destination, first); err != nil {
			t.Fatalf("the exact destination could not discard its reservation: %v", err)
		}
		if err := ConfirmHostLiveMigrationCancellation(ctx, authority, rebooted.Destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("a new boot could discard the original receiver: %v", err)
		}
		if err := ConfirmHostLiveMigrationCancellation(ctx, authority, destination, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("another operation could discard the receiver: %v", err)
		}
		if err := ConfirmHostLiveMigrationPreparation(ctx, authority, destination, first); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the cancelling receiver could open a new invocation: %v", err)
		}
	}
	if err := store.SealLiveMigrationCutover(ctx, first, nil); !errors.Is(err, ErrLiveMigrationCancelling) {
		t.Fatalf("cutover proceeded while the destination was being discarded: %v", err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("the source was allowed to start before cleanup completed: %v", err)
	}
	if err := store.CancelLiveMigration(ctx, first, nil, nil); !errors.Is(err, ErrLiveMigrationCancellationUnconfirmed) {
		t.Fatalf("unconfirmed cancellation released ownership: %v", err)
	}
	lostReply := errors.New("lost cancellation acknowledgement")
	unconfirmed := func(context.Context, Handoff) error { return lostReply }
	unexpectedDestination := func(context.Context, Handoff) error {
		t.Fatal("destination cleanup ran before the source confirmed cancellation")
		return nil
	}
	if err := store.CancelLiveMigration(ctx, first, unconfirmed, unexpectedDestination); !errors.Is(err, lostReply) {
		t.Fatalf("the source's lost reply did not stop cancellation: %v", err)
	}
	sourceConfirmed := false
	confirmSource := func(_ context.Context, move Handoff) error {
		if move != first {
			t.Fatalf("source received another operation: %v", move)
		}
		sourceConfirmed = true
		return nil
	}
	if err := store.CancelLiveMigration(ctx, first, confirmSource, unconfirmed); !sourceConfirmed || !errors.Is(err, lostReply) {
		t.Fatalf("the destination's lost reply did not stop cancellation: %v", err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("one acknowledgement unlocked the VM: %v", err)
	}
	sourceConfirmed = false
	confirmDestination := func(_ context.Context, move Handoff) error {
		if !sourceConfirmed || move != first {
			t.Fatal("destination confirmation was not bound to the confirmed source operation")
		}
		return nil
	}
	if err := store.CancelLiveMigration(ctx, first, confirmSource, confirmDestination); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelLiveMigration(ctx, first, unexpectedDestination, unexpectedDestination); err != nil {
		t.Fatalf("cancel replay: %v", err)
	}
	if err := store.Authorize(ctx, claim); err != nil {
		t.Fatalf("source authorization after cancellation: %v", err)
	}
	if err := store.ReserveLiveMigration(ctx, first); !errors.Is(err, ErrLiveMigrationCancelled) {
		t.Fatalf("cancelled operation ID was reusable: %v", err)
	}

	if err := store.ReserveLiveMigration(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := store.SealLiveMigrationCutover(ctx, other, nil); !errors.Is(err, ErrLiveMigrationNotReady) {
		t.Fatalf("cutover was sealed without source readiness: %v", err)
	}
	if err := store.SealLiveMigrationCutover(ctx, other, unconfirmed); !errors.Is(err, lostReply) {
		t.Fatalf("cutover was sealed after a lost readiness reply: %v", err)
	}
	ready := func(_ context.Context, move Handoff) error {
		if move != other {
			t.Fatalf("the source received readiness for another operation: %v", move)
		}
		if authority == "" {
			return nil
		}
		return ConfirmHostLiveMigrationSourceReadiness(ctx, authority, source, move)
	}
	if err := store.SealLiveMigrationCutover(ctx, other, ready); err != nil {
		t.Fatal(err)
	}
	if err := store.SealLiveMigrationCutover(ctx, other, nil); err != nil {
		t.Fatalf("a sealed operation could not be replayed: %v", err)
	}
	if authority != "" {
		if err := ConfirmHostLiveMigrationCutover(ctx, authority, source, other); err != nil {
			t.Fatalf("the exact source boot could not verify sealed cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationDestinationCutover(ctx, authority, destination, other); err != nil {
			t.Fatalf("the exact receiver boot could not verify sealed cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationDestinationCutover(ctx, authority, source, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the source could finalize as the receiving host: %v", err)
		}
		newBoot := source
		newBoot.BootID = fixtureID(32)
		if err := ConfirmHostLiveMigrationCutover(ctx, authority, newBoot, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("another source boot could retire the original process: %v", err)
		}
		if _, err := ReadHostLiveMigrationDestination(ctx, authority, destination, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the destination could resume before the source was fenced: %v", err)
		}
		if err := ConfirmHostLiveMigrationPreparation(ctx, authority, destination, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("another receiving QEMU could be started after cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationCancellation(ctx, authority, destination, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the receiver could be discarded after cutover: %v", err)
		}
		if err := ConfirmHostLiveMigrationSourceCancellation(ctx, authority, source, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the source could abort after cutover: %v", err)
		}
	}
	if err := store.BeginLiveMigrationCancellation(ctx, other); !errors.Is(err, ErrLiveMigrationCutover) {
		t.Fatalf("target cleanup was authorized after sealing: %v", err)
	}
	wrongProof := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		move.Previous.Owner.BootID = fixtureID(30)
		return FenceProof{Handoff: move, Evidence: "live-source-retired:abcde0123456789fabcde0123456789f"}, nil
	})
	if _, err := store.CommitLiveMigration(ctx, other, wrongProof); !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("fence from another source boot accepted: %v", err)
	}
	if err := store.Authorize(ctx, other.nextClaim()); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("invalid proof authorized a destination: %v", err)
	}
	wrongMethod := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		return FenceProof{Handoff: move, Evidence: "unrelated-fencing-method"}, nil
	})
	if _, err := store.CommitLiveMigration(ctx, other, wrongMethod); !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("an unrelated fencing method could activate the receiving VM: %v", err)
	}
	disconnected := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		for _, relay := range relays {
			relay.setConnected(false)
		}
		return FenceProof{Handoff: move, Evidence: "live-source-retired:abcde0123456789fabcde0123456789f"}, nil
	})
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, err = store.CommitLiveMigration(limited, other, disconnected)
	cancel()
	for _, relay := range relays {
		relay.setConnected(true)
	}
	if !errors.Is(err, ErrConsensusUnavailable) {
		t.Fatalf("lost quorum was reported as a successful commit: %v", err)
	}
	store, recovered := reopenOwnershipAfterPartition(t, config, other)
	reference := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		return FenceProof{Handoff: move, Evidence: "live-source-retired:abcde0123456789fabcde0123456789f"}, nil
	})
	if recovered.completed(other) {
		reference = unexpectedFence
	}
	newClaim, err := store.CommitLiveMigration(ctx, other, reference)
	if err != nil || newClaim != other.nextClaim() {
		t.Fatalf("resumed commit: %+v, %v", newClaim, err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("previous owner still authorized: %v", err)
	}
	if err := store.Authorize(ctx, newClaim); err != nil {
		t.Fatalf("new writer rejected: %v", err)
	}
	if authority != "" {
		if err := ConfirmHostLiveMigrationCutover(ctx, authority, source, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("an old source could still retire the guest after commit: %v", err)
		}
		if confirmed, err := ReadHostLiveMigrationDestination(ctx, authority, destination, other); err != nil || confirmed != newClaim {
			t.Fatalf("the exact receiving boot could not verify the committed claim: %+v, %v", confirmed, err)
		}
		if _, err := ReadHostLiveMigrationDestination(ctx, authority, rebooted.Destination, other); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("a new destination boot reused the completed migration: %v", err)
		}
	}
	if retry, err := store.CommitLiveMigration(ctx, other, unexpectedFence); err != nil || retry != newClaim {
		t.Fatalf("committed operation replay: %+v, %v", retry, err)
	}
	if err := store.ReserveLiveMigration(ctx, first); !errors.Is(err, ErrLiveMigrationCancelled) {
		t.Fatalf("another migration erased the cancellation record: %v", err)
	}

	race := Handoff{ID: fixtureID(31), Previous: newClaim, Destination: source, LiveMigration: true}
	if err := store.ReserveLiveMigration(ctx, race); err != nil {
		t.Fatal(err)
	}
	startedReadiness := make(chan struct{})
	finishReadiness := make(chan struct{})
	sealed := make(chan error, 1)
	go func() {
		sealed <- store.SealLiveMigrationCutover(ctx, race, func(context.Context, Handoff) error {
			close(startedReadiness)
			<-finishReadiness
			return nil
		})
	}()
	select {
	case <-startedReadiness:
	case err := <-sealed:
		t.Fatalf("cutover never checked readiness: %v", err)
	}
	cancelErr := store.BeginLiveMigrationCancellation(ctx, race)
	close(finishReadiness)
	if sealErr := <-sealed; cancelErr != nil || !errors.Is(sealErr, ErrOwnershipConflict) {
		t.Fatalf("a late readiness reply beat a persisted cancellation: cancel=%v, seal=%v", cancelErr, sealErr)
	}
	state, err := store.readLiveMigration(ctx, race)
	if err != nil || !state.pending(race) {
		t.Fatalf("the race lost the reserved ownership: %+v, %v", state, err)
	}
	if state.record.Phase != liveMigrationCancelling {
		t.Fatalf("the late readiness reply changed the cancelling phase: %+v", state.record)
	}
}

func publishTestLiveMigrationPresence(t *testing.T, ctx context.Context, client *clientv3.Client, clusterID string, node NodeBoot) clientv3.LeaseID {
	t.Helper()
	lease, err := client.Grant(ctx, 120)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Put(ctx, hostPresenceKey(clusterID, node.NodeID), string(data), clientv3.WithLease(lease.ID)); err != nil {
		t.Fatal(err)
	}
	return lease.ID
}
