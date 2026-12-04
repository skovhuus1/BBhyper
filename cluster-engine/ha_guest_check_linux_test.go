//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestNativeHAGuestCheck(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd")
	}
	store, _, _, _, configuration, cert := newOwnershipTestClusterWithObserver(t, binary)
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	clusterID := fixtureID(1)
	source := NodeBoot{NodeID: fixtureID(36), BootID: fixtureID(990)}
	destination := NodeBoot{NodeID: fixtureID(37), BootID: fixtureID(991)}
	target := HAGuestCheckTarget{InvocationID: strings.Repeat("a", 32)}
	admin, err := newQuorumClient(configuration)
	check(err)
	defer admin.Close()
	enableMembershipAuthorization(t, admin)
	const role = "ha-guest-check-fixture"
	_, err = admin.RoleAdd(ctx, role)
	check(err)
	grant := func(prefix string, permission clientv3.PermissionType) {
		t.Helper()
		_, err := admin.RoleGrantPermission(ctx, role, prefix, clientv3.GetPrefixRangeEnd(prefix), permission)
		check(err)
	}
	queue := haGuestCheckPrefix + clusterID + "/" + destination.NodeID + "/"
	grant(queue, clientv3.PermissionType(clientv3.PermRead))
	grant(haEventPrefix+clusterID+"/"+destination.NodeID+"/", clientv3.PermissionType(clientv3.PermReadWrite))
	grant(ownershipPrefix+clusterID+"/", clientv3.PermissionType(clientv3.PermReadWrite))
	_, err = admin.UserGrantRole(ctx, destination.NodeID, role)
	check(err)
	configuration.ClientCert = cert
	node, err := newQuorumClient(configuration)
	check(err)
	defer node.Close()
	scoped := newOwnershipStore(node.KV, configuration.ClusterID)
	if err := scoped.checkGuestQueueAccess(ctx, clusterID, destination.NodeID); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("read-only access passed the queue preflight: %v", err)
	}
	grant(queue, clientv3.PermissionType(clientv3.PermReadWrite))
	check(scoped.checkGuestQueueAccess(ctx, clusterID, destination.NodeID))
	if err := scoped.checkGuestQueueAccess(ctx, clusterID, source.NodeID); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the destination could check another node's queue: %v", err)
	}
	if rows, err := admin.Get(ctx, queue, clientv3.WithPrefix()); err != nil || len(rows.Kvs) != 0 {
		t.Fatalf("the permission preflight wrote a queue item: %+v, %v", rows, err)
	}
	seed := func(sequence int) Handoff {
		t.Helper()
		vm := VM{ClusterID: clusterID, ID: fixtureID(sequence)}
		move := Handoff{ID: fixtureID(sequence + 100), Previous: Claim{VM: vm, Owner: source, Generation: 1},
			Destination: destination, HAApproval: fixtureID(sequence + 200)}
		record := Ownership{Claim: move.nextClaim(), Fenced: &FenceProof{Handoff: move, Evidence: "fixture confirmed fencing"}}
		written, err := store.write(ctx, record, 0)
		check(err)
		if !written {
			t.Fatal("could not initialize fixture ownership")
		}
		return move
	}
	success := seed(995)
	check(scoped.confirmHAStart(ctx, success, &target))
	check(scoped.confirmHAStart(ctx, success, &target))
	owner, revision, err := scoped.read(ctx, success.Previous.VM)
	check(err)
	waiting, err := admin.Get(ctx, queue, clientv3.WithPrefix())
	check(err)
	if !owner.HAStartConfirmed || len(waiting.Kvs) != 1 || waiting.Kvs[0].ModRevision != revision {
		t.Fatalf("start confirmation and queued check were not atomic: %+v, %+v", owner, waiting.Kvs)
	}
	before, err := scoped.readHAEventPage(ctx, clusterID, destination.NodeID, HAEventCursor{})
	check(err)
	if len(before.Entries) != 0 {
		t.Fatalf("journal reported a result before the guest was checked: %+v", before)
	}
	_, err = scoped.reconcileGuestChecks(ctx, clusterID, destination, 0, func(_ context.Context, claim Claim, got HAGuestCheckTarget) (string, error) {
		if claim != success.nextClaim() || got != target {
			return "", fmt.Errorf("the checker did not bind the probe to the confirmed invocation: %+v, %+v", claim, got)
		}
		return HAGuestResponsive, nil
	})
	check(err)
	raced := seed(996)
	check(scoped.confirmHAStart(ctx, raced, &target))
	_, err = scoped.reconcileGuestChecks(ctx, clusterID, destination, 0, func(_ context.Context, claim Claim, _ HAGuestCheckTarget) (string, error) {
		_, revision, err := store.read(ctx, claim.VM)
		if err != nil {
			return "", err
		}
		move := Handoff{ID: fixtureID(999), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(38), BootID: fixtureID(992)}}
		replacement := Ownership{Claim: move.nextClaim(), Fenced: &FenceProof{Handoff: move, Evidence: "fixture confirmed a second fence"}}
		written, err := store.write(ctx, replacement, revision)
		if err != nil || !written {
			return "", errors.Join(errors.New("fixture owner could not change"), err)
		}
		return HAGuestResponsive, nil
	})
	check(err)
	changedBoot := seed(997)
	check(scoped.confirmHAStart(ctx, changedBoot, &target))
	newBoot := NodeBoot{NodeID: destination.NodeID, BootID: fixtureID(993)}
	_, err = scoped.reconcileGuestChecks(ctx, clusterID, newBoot, 0, func(context.Context, Claim, HAGuestCheckTarget) (string, error) {
		return "", errors.New("a changed VM or boot reached the probe")
	})
	check(err)
	expired := seed(998)
	pending := HAFailoverEvent{Handoff: expired, ConfirmedAt: time.Now().UTC().Add(-haGuestCheckTimeout - time.Second)}
	owner, revision, err = scoped.read(ctx, expired.Previous.VM)
	check(err)
	body, err := json.Marshal(pendingHAGuestCheck{Event: pending, Target: target})
	check(err)
	owner.HAStartConfirmed = true
	written, err := scoped.writeOwnership(ctx, owner, revision, []clientv3.Op{clientv3.OpPut(pending.guestCheckKey(), string(body))})
	check(err)
	if !written {
		t.Fatal("could not initialize an expired pending check")
	}
	_, err = scoped.reconcileGuestChecks(ctx, clusterID, destination, 0, func(context.Context, Claim, HAGuestCheckTarget) (string, error) {
		return "", errors.New("an expired check reached the probe")
	})
	check(err)
	page, err := scoped.readHAEventPage(ctx, clusterID, destination.NodeID, before.Next)
	check(err)
	wanted := map[Handoff]string{success: HAGuestResponsive, raced: HAGuestInterrupted, changedBoot: HAGuestInterrupted, expired: HAGuestTimedOut}
	for _, entry := range page.Entries {
		state, ok := wanted[entry.Event.Handoff]
		if !ok || entry.Event.GuestCheck == nil || entry.Event.GuestCheck.State != state {
			t.Fatalf("unexpected guest check result: %+v", entry)
		}
		delete(wanted, entry.Event.Handoff)
	}
	if len(wanted) != 0 {
		t.Fatalf("expected four distinct completed events, missing: %+v", wanted)
	}
	waiting, err = admin.Get(ctx, queue, clientv3.WithPrefix())
	check(err)
	if len(waiting.Kvs) != 0 {
		t.Fatalf("completed results left pending work: %+v", waiting.Kvs)
	}
}
