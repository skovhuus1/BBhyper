//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHAOutages(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	store, members, _, _, config, observer := newOwnershipTestClusterWithObserver(t, binary)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, err := newQuorumClient(config)
	check(err)
	defer admin.Close()
	enableMembershipAuthorization(t, admin)

	clusterID := fixtureID(1)
	const role = "ha-outage-observer"
	_, err = admin.RoleAdd(ctx, role)
	check(err)
	for _, root := range []string{haProtectionPrefix, hostPresencePrefix} {
		prefix := root + clusterID + "/"
		_, err = admin.RoleGrantPermission(ctx, role, prefix, clientv3.GetPrefixRangeEnd(prefix), clientv3.PermissionType(clientv3.PermRead))
		check(err)
	}
	_, err = admin.UserGrantRole(ctx, fixtureID(37), role)
	check(err)
	readConfig := config
	readConfig.ClientCert = observer
	client, err := openAuthorizedQuorum(ctx, readConfig, false)
	check(err)
	defer client.Close()
	reader := newOwnershipStore(client.KV, config.ClusterID)

	vm := VM{ClusterID: clusterID, ID: fixtureID(126)}
	source := NodeBoot{NodeID: fixtureID(37), BootID: fixtureID(127)}
	preferred := NodeBoot{NodeID: fixtureID(128), BootID: fixtureID(129)}
	fallback := NodeBoot{NodeID: fixtureID(130), BootID: fixtureID(131)}
	unapproved := NodeBoot{NodeID: fixtureID(132), BootID: fixtureID(133)}
	publish := func(node NodeBoot, lease clientv3.LeaseID) {
		t.Helper()
		_, err := admin.Put(ctx, hostPresenceKey(clusterID, node.NodeID),
			string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease))
		check(err)
	}
	destinationLease, err := admin.Grant(ctx, 90)
	check(err)
	publish(fallback, destinationLease.ID)
	publish(unapproved, destinationLease.ID)
	claim, err := store.Bootstrap(ctx, vm, source)
	check(err)
	sourceLease, err := admin.Grant(ctx, 6)
	check(err)
	publish(source, sourceLease.ID)
	plan := HAPlan{Source: claim, DefinitionRevision: strings.Repeat("a", 64),
		Volume: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, DiskBytes: 1 << 30,
		Destinations: []string{preferred.NodeID, fallback.NodeID}}
	policy, err := store.changeHAProtection(ctx, HAProtectionChange{VM: vm, OperationID: fixtureID(134), Plan: &plan})
	check(err)
	expect := func(destinations ...NodeBoot) HAOutageSnapshot {
		t.Helper()
		snapshot, err := reader.observeHAOutages(ctx, clusterID)
		check(err)
		if snapshot.QuorumRevision <= 0 || len(snapshot.PendingHandoffs) != 0 {
			t.Fatalf("unexpected snapshot revision or pending HA handoffs: %+v", snapshot)
		}
		if destinations == nil {
			if len(snapshot.Outages) != 0 {
				t.Fatalf("unexpected HA outages: %+v", snapshot.Outages)
			}
		} else if len(snapshot.Outages) != 1 || !snapshot.Outages[0].Protection.matches(policy) ||
			!slices.Equal(snapshot.Outages[0].PresentDestinations, destinations) {
			t.Fatalf("unexpected HA outages: %+v, want live destinations %+v", snapshot.Outages, destinations)
		}
		return snapshot
	}
	healthy := expect()
	awaitHostPresence(t, readConfig, clusterID, source.NodeID, "", 12*time.Second)
	outage := expect(fallback)
	if outage.QuorumRevision <= healthy.QuorumRevision {
		t.Fatal("the outage did not come from a newer quorum revision")
	}
	historical := HAOutageSnapshot{QuorumRevision: healthy.QuorumRevision}
	if err := reader.collectHAState(ctx, policy, &historical); err != nil || len(historical.Outages) != 0 || len(historical.PendingHandoffs) != 0 {
		t.Fatalf("a historical snapshot mixed in a later lease expiry: %+v, %v", historical, err)
	}
	publish(preferred, destinationLease.ID)
	expect(preferred, fallback)
	_, err = admin.Delete(ctx, hostPresenceKey(clusterID, preferred.NodeID))
	check(err)
	_, err = admin.Delete(ctx, hostPresenceKey(clusterID, fallback.NodeID))
	check(err)
	expect([]NodeBoot{}...)
	publish(preferred, destinationLease.ID)
	publish(fallback, destinationLease.ID)
	current, err := store.Observe(ctx, vm)
	check(err)
	if current.Claim != claim || current.Pending != nil {
		t.Fatalf("detecting an outage changed ownership: %+v", current)
	}

	restarted := source
	restarted.BootID = fixtureID(135)
	publish(restarted, destinationLease.ID)
	expect()
	_, err = admin.Delete(ctx, hostPresenceKey(clusterID, restarted.NodeID))
	check(err)
	expect(preferred, fallback)

	handoff := Handoff{ID: fixtureID(136), Previous: claim, Destination: preferred}
	_, err = store.Transfer(ctx, handoff, testFencer(func(context.Context, Handoff) (FenceProof, error) {
		return FenceProof{}, ErrFencingUnconfirmed
	}))
	if !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("could not create the pending handoff fixture: %v", err)
	}
	expect()
	_, err = admin.Delete(ctx, vm.key())
	check(err)
	expect()
	_, err = store.Bootstrap(ctx, vm, source)
	check(err)
	expect(preferred, fallback)

	signalTestVotes(t, members[1:], syscall.SIGSTOP)
	defer signalTestVotes(t, members[1:], syscall.SIGCONT)
	isolated, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if snapshot, err := reader.observeHAOutages(isolated, clusterID); snapshot.QuorumRevision != 0 ||
		!errors.Is(err, ErrConsensusUnavailable) {
		t.Fatalf("lack of quorum yielded an authoritative snapshot: %+v, %v", snapshot, err)
	}
	t.Log("quorum distinguished an expired heartbeat from a restarted source, unknown ownership, a pending handoff and unavailable votes")
}
