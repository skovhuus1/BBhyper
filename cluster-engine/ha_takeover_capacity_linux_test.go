//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHATakeoverCapacity(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	store, _, _, _, configuration, memberCert := newOwnershipTestClusterWithObserver(t, binary)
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
	clusterID := fixtureID(1)
	source := NodeBoot{NodeID: fixtureID(601), BootID: fixtureID(602)}
	preferred := NodeBoot{NodeID: fixtureID(603), BootID: fixtureID(604)}
	fallback := NodeBoot{NodeID: fixtureID(605), BootID: fixtureID(606)}
	publish := func(node NodeBoot) clientv3.LeaseID {
		t.Helper()
		lease, err := client.Grant(ctx, 90)
		check(err)
		_, err = client.Put(ctx, hostPresenceKey(clusterID, node.NodeID),
			string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease.ID))
		check(err)
		return lease.ID
	}
	sourceLease := publish(source)
	publish(preferred)
	fallbackLease := publish(fallback)
	requirement := HAResources{VCPUs: 2, MemoryMiB: 1024}
	_, err = store.changeHAAdmission(ctx, HAAdmissionChange{ClusterID: clusterID, OperationID: fixtureID(607),
		Plan: &HAAdmissionPlan{Failures: 1, Hosts: []HAHostBudget{
			{NodeID: source.NodeID, Available: HAResources{VCPUs: 4, MemoryMiB: 2048}},
			{NodeID: preferred.NodeID, Available: requirement}, {NodeID: fallback.NodeID, Available: requirement},
		}}})
	check(err)
	protect := func(id, approval string, destinations ...string) HAProtectionChange {
		t.Helper()
		vm := VM{ClusterID: clusterID, ID: id}
		claim, err := store.Bootstrap(ctx, vm, source)
		check(err)
		request := HAProtectionChange{VM: vm, OperationID: approval, Plan: &HAPlan{
			Source: claim, Destinations: destinations, Resources: requirement, Automatic: true,
			DefinitionRevision: strings.Repeat("a", 64), DiskBytes: 1 << 30,
			Volume: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"},
		}}
		_, err = store.changeHAProtection(ctx, request)
		check(err)
		return request
	}
	a := protect(fixtureID(610), fixtureID(611), preferred.NodeID, fallback.NodeID)
	b := protect(fixtureID(620), fixtureID(621), preferred.NodeID)
	ready := func(policy HAProtectionChange, host NodeBoot) {
		t.Helper()
		lease, err := client.Grant(ctx, 90)
		check(err)
		check(store.recordHAReadiness(ctx, HAReadiness{VM: policy.VM, Destination: host,
			ApprovalID: policy.OperationID, DefinitionRevision: policy.Plan.DefinitionRevision}, lease.ID))
	}
	ready(a, preferred)
	ready(a, fallback)
	moveA := Handoff{ID: fixtureID(612), Previous: a.Plan.Source, Destination: preferred, HAApproval: a.OperationID}
	_, err = client.Revoke(ctx, sourceLease)
	check(err)
	selection, _, err := store.chooseHAPlacement(ctx, a.VM, true)
	check(err)
	if selection.Destination == nil || *selection.Destination != fallback {
		t.Fatalf("preferred host was not reserved for the VM with no alternative: %+v", selection)
	}
	if err := store.reserveHAHandoff(ctx, moveA); !errors.Is(err, ErrHAAdmissionDenied) {
		t.Fatalf("manual recovery bypassed the reserve: %v", err)
	}
	state, err := store.Observe(ctx, a.VM)
	check(err)
	if state.Pending != nil || state.Fenced != nil {
		t.Fatalf("a denied takeover modified ownership: %+v", state)
	}

	sourceLease = publish(source)
	b.ExpectedGeneration, b.OperationID = 1, fixtureID(622)
	b.Plan.Destinations = append(b.Plan.Destinations, fallback.NodeID)
	_, err = store.changeHAProtection(ctx, b)
	check(err)
	ready(b, preferred)
	ready(b, fallback)
	_, err = client.Revoke(ctx, sourceLease)
	check(err)
	moveB := Handoff{ID: fixtureID(623), Previous: b.Plan.Source, Destination: preferred, HAApproval: b.OperationID}

	enableMembershipAuthorization(t, client)
	const role = "takeover-fixture"
	_, err = client.RoleAdd(ctx, role)
	check(err)
	for _, prefix := range []string{haProtectionPrefix, hostPresencePrefix, haReadinessPrefix, ownershipPrefix} {
		key := prefix + clusterID + "/"
		_, err = client.RoleGrantPermission(ctx, role, key, clientv3.GetPrefixRangeEnd(key), clientv3.PermissionType(clientv3.PermRead))
		check(err)
	}
	_, err = client.RoleGrantPermission(ctx, role, ownershipPrefix, "", clientv3.PermissionType(clientv3.PermRead))
	check(err)
	_, err = client.RoleGrantPermission(ctx, role, a.VM.key(), "", clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	_, err = client.UserGrantRole(ctx, fixtureID(37), role)
	check(err)
	_, err = client.UserRevokeRole(ctx, fixtureID(37), "vm-observer")
	check(err)
	configuration.ClientCert = memberCert
	member, closeMember, err := OpenOwnershipStore(ctx, configuration)
	check(err)
	defer closeMember()
	if _, err := member.kv.Put(ctx, haTakeoverAdmissionKey(clusterID), "{}"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the destination gained permission to edit the capacity policy: %v", err)
	}
	oldPresence, err := member.haHandoffConditions(ctx, moveA)
	check(err)
	_, err = client.Revoke(ctx, fallbackLease)
	check(err)
	confirmed, err := member.kv.Txn(ctx).If(oldPresence...).Then(clientv3.OpGet(a.VM.key())).Commit()
	check(err)
	if confirmed.Succeeded {
		t.Fatal("the captured placement was still valid after another candidate lost its heartbeat")
	}
	publish(fallback)
	staleChecks := make([][]clientv3.Cmp, 2)
	staleChecks[0], err = member.haHandoffConditions(ctx, moveA)
	check(err)
	staleChecks[1], err = store.haHandoffConditions(ctx, moveB)
	check(err)
	moves := []Handoff{moveA, moveB}
	stores := []*OwnershipStore{member, store}
	start := make(chan struct{})
	results := make(chan struct {
		index int
		err   error
	}, len(moves))
	for index := range moves {
		go func() {
			<-start
			results <- struct {
				index int
				err   error
			}{index, stores[index].reserveHAHandoff(ctx, moves[index])}
		}()
	}
	close(start)
	winner := -1
	for range moves {
		result := <-results
		if result.err == nil {
			if winner != -1 {
				t.Fatal("two simultaneous failovers reserved the same vCPU and RAM")
			}
			winner = result.index
		} else if !errors.Is(result.err, ErrHAAdmissionDenied) && !errors.Is(result.err, ErrHAHandoffBlocked) {
			t.Fatal(result.err)
		}
	}
	if winner == -1 {
		t.Fatal("neither VM reserved the available budget")
	}
	loser := 1 - winner
	previous, revision, err := stores[loser].read(ctx, moves[loser].Previous.VM)
	check(err)
	previous.Pending = &moves[loser]
	committed, err := stores[loser].write(ctx, previous, revision, staleChecks[loser]...)
	check(err)
	if committed {
		t.Fatal("a stale capacity snapshot accepted a second reservation")
	}
	_, err = stores[winner].Transfer(ctx, moves[winner], testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		return FenceProof{Handoff: move, Evidence: "disposable source fenced"}, nil
	}))
	check(err)
	selection, _, err = stores[loser].chooseHAPlacement(ctx, moves[loser].Previous.VM, true)
	check(err)
	if selection.Destination == nil || *selection.Destination != fallback {
		t.Fatalf("the committed VM lost its capacity charge: %+v", selection)
	}
	moves[loser].Destination = fallback
	check(stores[loser].reserveHAHandoff(ctx, moves[loser]))
	_, err = store.changeHAAdmission(ctx, HAAdmissionChange{ClusterID: clusterID, OperationID: fixtureID(624), ExpectedGeneration: 1})
	check(err)
	capacity, _, err := member.readHATakeoverCapacity(ctx, a.VM)
	check(err)
	if capacity != nil {
		t.Fatal("the previous reserve was still enforced after the administrator disabled the policy")
	}
}
