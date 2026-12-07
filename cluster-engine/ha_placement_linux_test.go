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

func TestNativeHAPlacement(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	store, _, _, _, configuration, _ := newOwnershipTestClusterWithObserver(t, binary)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	client, err := newQuorumClient(configuration)
	check(err)
	defer client.Close()
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(230)}
	source := NodeBoot{NodeID: fixtureID(231), BootID: fixtureID(232)}
	preferred := NodeBoot{NodeID: fixtureID(233), BootID: fixtureID(234)}
	fallback := NodeBoot{NodeID: fixtureID(235), BootID: fixtureID(236)}
	reportLease := func() clientv3.LeaseID {
		t.Helper()
		lease, err := client.Grant(ctx, 30)
		check(err)
		return lease.ID
	}
	publish := func(node NodeBoot) clientv3.LeaseID {
		t.Helper()
		lease := reportLease()
		_, err := client.Put(ctx, hostPresenceKey(vm.ClusterID, node.NodeID),
			string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease))
		check(err)
		return lease
	}
	revoke := func(lease clientv3.LeaseID) {
		t.Helper()
		_, err := client.Revoke(ctx, lease)
		check(err)
	}
	sourceLease := publish(source)
	publish(preferred)
	publish(fallback)
	claim, err := store.Bootstrap(ctx, vm, source)
	check(err)
	plan := HAPlan{Source: claim, Automatic: true, Destinations: []string{preferred.NodeID, fallback.NodeID},
		DefinitionRevision: strings.Repeat("a", 64),
		Volume:             storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, DiskBytes: 1 << 30}
	policy, err := store.changeHAProtection(ctx, HAProtectionChange{
		VM: vm, OperationID: fixtureID(237), Plan: &plan,
	})
	check(err)
	report := func(node NodeBoot) HAReadiness {
		return HAReadiness{VM: vm, Destination: node, ApprovalID: policy.OperationID, DefinitionRevision: plan.DefinitionRevision}
	}
	expect := func(want NodeBoot) []clientv3.Cmp {
		t.Helper()
		placement, checks, err := store.chooseHAPlacement(ctx, vm, false)
		check(err)
		var chosen NodeBoot
		if placement.Destination != nil {
			chosen = *placement.Destination
		}
		if placement.ApprovalID != policy.OperationID || chosen != want {
			t.Fatalf("unexpected HA placement %+v, want %+v", placement, want)
		}
		return checks
	}
	fallbackLease := reportLease()
	check(store.recordHAReadiness(ctx, report(fallback), fallbackLease))
	expect(NodeBoot{})
	revoke(sourceLease)
	fallbackChecks := expect(fallback)

	stale := report(preferred)
	stale.ApprovalID = fixtureID(238)
	preferredLease := reportLease()
	if err := store.recordHAReadiness(ctx, stale, preferredLease); !errors.Is(err, ErrHAProtectionConflict) {
		t.Fatalf("an outdated policy became ready: %v", err)
	}
	check(store.recordHAReadiness(ctx, report(preferred), preferredLease))
	expect(preferred)
	controller := LiveMigrationAuthority{scope: LiveMigrationQuorumScope{ClusterID: vm.ClusterID}, store: store}
	paused, err := controller.ChangeHostPlacement(ctx, preferred.NodeID, HostPlacementChange{ID: fixtureID(772), Paused: true})
	check(err)
	expect(fallback)
	if err := store.reserveHAHandoff(ctx, Handoff{ID: fixtureID(773), Previous: claim, Destination: preferred, HAApproval: policy.OperationID}); !errors.Is(err, ErrHostPlacementPaused) {
		t.Fatalf("manual HA could reserve a paused destination: %v", err)
	}
	_, err = controller.ChangeHostPlacement(ctx, preferred.NodeID, HostPlacementChange{ID: fixtureID(774), Revision: paused.Revision})
	check(err)
	expect(preferred)
	current, revision, err := store.read(ctx, vm)
	check(err)
	move := Handoff{ID: fixtureID(239), Previous: claim, Destination: fallback,
		HAApproval: policy.OperationID, HAPlacement: true}
	current.Pending = &move
	written, err := store.write(ctx, current, revision, fallbackChecks...)
	check(err)
	if written {
		t.Fatal("an earlier snapshot overrode the new preferred destination")
	}
	if err := store.reserveHAHandoff(ctx, move); !errors.Is(err, ErrHAPlacementChanged) {
		t.Fatalf("a non-selected host reserved the VM: %v", err)
	}

	restarted := preferred
	restarted.BootID = fixtureID(240)
	restartedLease := publish(restarted)
	expect(fallback)
	revoke(fallbackLease)
	expect(NodeBoot{})
	if err := store.recordHAReadiness(ctx, report(preferred), preferredLease); !errors.Is(err, ErrHADestinationUnconfirmed) {
		t.Fatalf("a previous boot could renew readiness: %v", err)
	}
	check(store.recordHAReadiness(ctx, report(restarted), preferredLease))
	expect(restarted)
	move.Destination = restarted
	move.HAAutomatic = true
	check(store.reserveHAHandoff(ctx, move))
	_, err = store.compareFreshHAReadiness(ctx, move)
	check(err)
	revoke(preferredLease)
	if _, err := store.compareFreshHAReadiness(ctx, move); !errors.Is(err, ErrHAReadinessUnconfirmed) {
		t.Fatalf("the fencing guard accepted an expired readiness lease: %v", err)
	}
	final, err := store.Observe(ctx, vm)
	check(err)
	if final.Pending == nil || *final.Pending != move || final.Claim != claim || final.Fenced != nil {
		t.Fatalf("placement granted write ownership without fencing: %+v", final)
	}

	alternate := move
	alternate.Destination = fallback
	freshFallback := reportLease()
	if err := store.recordHAReadiness(ctx, report(fallback), freshFallback); !errors.Is(err, ErrHAReadinessUnconfirmed) {
		t.Fatalf("a fallback could replace a reservation on a live host: %v", err)
	}
	revoke(restartedLease)
	check(store.recordHAReadiness(ctx, report(fallback), freshFallback))
	placement, _, err := store.chooseHAPlacement(ctx, vm, true)
	check(err)
	if placement.Destination == nil || *placement.Destination != fallback {
		t.Fatalf("no automatic fallback after pending holder disappeared: %+v", placement)
	}
	wrong := alternate
	wrong.ID = fixtureID(241)
	if err := store.reserveHAHandoff(ctx, wrong); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a fallback with a different operation id replaced the reservation: %v", err)
	}
	returned := publish(restarted)
	if err := store.reserveHAHandoff(ctx, alternate); !errors.Is(err, ErrHAPlacementChanged) {
		t.Fatalf("a returned holder was displaced: %v", err)
	}
	revoke(returned)
	check(store.reserveHAHandoff(ctx, alternate))
	calls := 0
	fencer := testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		calls++
		return FenceProof{Handoff: move, Evidence: "disposable source isolated"}, nil
	})
	if _, err := store.Transfer(ctx, move, fencer); !errors.Is(err, ErrOwnershipConflict) || calls != 0 {
		t.Fatalf("the replaced holder could still fence or take ownership: %v, calls=%d", err, calls)
	}
	recovered, err := store.Transfer(ctx, alternate, fencer)
	check(err)
	if recovered != alternate.nextClaim() || calls != 1 {
		t.Fatalf("the fallback did not receive the single fenced write claim: %+v, calls=%d", recovered, calls)
	}
}
