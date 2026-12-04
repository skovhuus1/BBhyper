//go:build linux

package cluster

import (
	"errors"
	"os"
	"strings"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHAAdmission(t *testing.T) {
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
	clusterID := fixtureID(1)
	hostA := NodeBoot{NodeID: fixtureID(90), BootID: fixtureID(91)}
	hostB := NodeBoot{NodeID: fixtureID(92), BootID: fixtureID(93)}
	hostC := fixtureID(94)
	for _, node := range []NodeBoot{hostA, hostB} {
		lease, err := client.Grant(ctx, 90)
		check(err)
		_, err = client.Put(ctx, hostPresenceKey(clusterID, node.NodeID), string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease.ID))
		check(err)
	}

	request := func(vmID string, source NodeBoot, first, second, operation string) HAProtectionChange {
		t.Helper()
		vm := VM{ClusterID: clusterID, ID: vmID}
		claim, err := store.Bootstrap(ctx, vm, source)
		check(err)
		return HAProtectionChange{VM: vm, OperationID: operation, Plan: &HAPlan{
			Source: claim, Destinations: []string{first, second}, Resources: HAResources{VCPUs: 1, MemoryMiB: 1152},
			DefinitionRevision: strings.Repeat("a", 64),
			Volume:             storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, DiskBytes: 1 << 30,
		}}
	}
	a := request(fixtureID(95), hostA, hostB.NodeID, hostC, fixtureID(96))
	b := request(fixtureID(97), hostB, hostA.NodeID, hostC, fixtureID(98))
	budget := HAResources{VCPUs: 2, MemoryMiB: 2048}
	plan := HAAdmissionPlan{Failures: 1, Hosts: []HAHostBudget{
		{NodeID: hostA.NodeID, Available: budget}, {NodeID: hostB.NodeID, Available: budget}, {NodeID: hostC, Available: budget},
	}}
	set := HAAdmissionChange{ClusterID: clusterID, OperationID: fixtureID(99), Plan: &plan}
	n1, err := store.changeHAAdmission(ctx, set)
	check(err)
	replay, err := store.changeHAAdmission(ctx, set)
	check(err)
	if !replay.matches(n1) {
		t.Fatalf("retry changed admission policy: %+v -> %+v", n1, replay)
	}
	_, err = store.changeHAProtection(ctx, a)
	check(err)
	_, err = store.changeHAProtection(ctx, b)
	check(err)

	n2Plan := plan
	n2Plan.Failures = 2
	n2 := HAAdmissionChange{ClusterID: clusterID, OperationID: fixtureID(100), ExpectedGeneration: 1, Plan: &n2Plan}
	var denied *HAAdmissionError
	if _, err := store.changeHAAdmission(ctx, n2); !errors.As(err, &denied) || len(denied.Report.FailedHosts) != 2 {
		t.Fatalf("N+2 was accepted without capacity for the pair of simultaneous losses: %v", err)
	}
	for i, policy := range []HAProtectionChange{a, b} {
		_, err := store.changeHAProtection(ctx, HAProtectionChange{
			VM: policy.VM, ExpectedGeneration: 1, OperationID: fixtureID(101 + i),
		})
		check(err)
	}
	_, err = store.changeHAAdmission(ctx, n2)
	check(err)
	replay, err = store.changeHAAdmission(ctx, set)
	check(err)
	if !replay.matches(n1) {
		t.Fatalf("later policy erased the original receipt: %+v", replay)
	}
	stale := set
	stale.ExpectedGeneration = 2
	if _, err := store.changeHAAdmission(ctx, stale); !errors.Is(err, ErrHAAdmissionConflict) {
		t.Fatalf("an earlier operation id was reused to change policy: %v", err)
	}

	a.OperationID, a.ExpectedGeneration = fixtureID(103), 2
	b.OperationID, b.ExpectedGeneration = fixtureID(104), 2
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, candidate := range []HAProtectionChange{a, b} {
		go func() {
			<-start
			_, err := store.changeHAProtection(ctx, candidate)
			results <- err
		}()
	}
	close(start)
	approved := 0
	for range 2 {
		if err := <-results; err == nil {
			approved++
		} else if !errors.Is(err, ErrHAAdmissionDenied) {
			t.Fatalf("a concurrent proposal did not recheck capacity: %v", err)
		}
	}
	if approved != 1 {
		t.Fatalf("the same N+2 reserve was consumed by %d approvals", approved)
	}
	status, err := store.observeHAAdmission(ctx, clusterID)
	check(err)
	if status.Admission.Generation != 2 || status.Report == nil || !status.Report.Covered || status.Report.CheckedScenarios != 7 {
		t.Fatalf("unexpected N+2 admission status: %+v", status)
	}
	active, err := store.listHAProtection(ctx, clusterID)
	check(err)
	if len(active) != 1 {
		t.Fatalf("the rejected approval reached quorum: %+v", active)
	}

	_, err = client.Put(ctx, haAdmissionPrefix+clusterID, "{}")
	check(err)
	if _, err := store.observeHAAdmission(ctx, clusterID); !errors.Is(err, ErrHAAdmissionInvalid) {
		t.Fatalf("an incomplete admission record was interpreted as admission disabled: %v", err)
	}
}
