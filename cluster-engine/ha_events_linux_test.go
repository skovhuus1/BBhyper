//go:build linux

package cluster

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestNativeHAEventJournal(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd")
	}
	store, _, _, _, configuration := newOwnershipTestCluster(t, binary)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	clusterID := fixtureID(1)
	source := NodeBoot{NodeID: fixtureID(36), BootID: fixtureID(950)}
	destination := NodeBoot{NodeID: fixtureID(37), BootID: fixtureID(951)}
	var expected []Handoff
	for i := haEventPageSize + 3; i > 0; i-- {
		vm := VM{ClusterID: clusterID, ID: fixtureID(1000 + i)}
		move := Handoff{ID: fixtureID(1100 + i), Previous: Claim{VM: vm, Owner: source, Generation: 1},
			Destination: destination, HAApproval: fixtureID(1200 + i)}
		record := Ownership{Claim: move.nextClaim(), Fenced: &FenceProof{Handoff: move, Evidence: "fixture confirmed fencing"}}
		written, err := store.write(ctx, record, 0)
		check(err)
		if !written {
			t.Fatal("could not initialize fixture ownership")
		}
		check(store.confirmHAStart(ctx, move, nil))
		expected = append(expected, move)
	}
	page, err := store.readHAEventPage(ctx, clusterID, destination.NodeID, HAEventCursor{})
	check(err)
	if len(page.Entries) != haEventPageSize {
		t.Fatalf("first page has %d events, wanted %d", len(page.Entries), haEventPageSize)
	}
	admin, err := newQuorumClient(configuration)
	check(err)
	defer admin.Close()
	_, err = admin.Compact(ctx, page.Next.Revision)
	check(err)
	for i, entry := range page.Entries {
		if entry.Event.Handoff != expected[i] {
			t.Fatalf("event %d was returned out of order: %+v", i, entry)
		}
	}
	tail, err := store.readHAEventPage(ctx, clusterID, destination.NodeID, page.Next)
	check(err)
	if len(tail.Entries) != 3 {
		t.Fatalf("cursor lost the retained tail: %+v", tail)
	}
	for i, entry := range tail.Entries {
		if entry.Event.Handoff != expected[i+haEventPageSize] {
			t.Fatalf("tail event %d was returned out of order: %+v", i, entry)
		}
	}
	empty, err := store.readHAEventPage(ctx, clusterID, destination.NodeID, tail.Next)
	check(err)
	if len(empty.Entries) != 0 {
		t.Fatalf("journal replayed consumed events: %+v", empty)
	}
	stale := tail.Next
	stale.ClusterID = fixtureID(2)
	reset, err := store.readHAEventPage(ctx, clusterID, destination.NodeID, stale)
	check(err)
	if len(reset.Entries) != haEventPageSize || reset.Entries[0] != page.Entries[0] {
		t.Fatalf("a cursor from another cluster hid retained events: %+v", reset)
	}
}
