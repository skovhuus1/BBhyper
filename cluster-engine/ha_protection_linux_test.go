//go:build linux

package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHAProtection(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	store, _, _, authority, config, observer := newOwnershipTestClusterWithObserver(t, binary)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	clusterID := fixtureID(1)
	node := NodeBoot{NodeID: fixtureID(37), BootID: fixtureID(86)}
	vm := VM{ClusterID: clusterID, ID: fixtureID(87)}
	claim, err := store.Bootstrap(ctx, vm, node)
	check(err)
	plan := HAPlan{Source: claim, DefinitionRevision: strings.Repeat("a", 64),
		Volume: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, DiskBytes: 1 << 30,
		Destinations: []string{fixtureID(88), fixtureID(89)}, GuestUplinkSlots: 1 << 1}
	request := HAProtectionChange{VM: vm, OperationID: fixtureID(90), Plan: &plan}
	admin, err := newQuorumClient(config)
	check(err)
	defer admin.Close()
	enableMembershipAuthorization(t, admin)

	if _, err := store.changeHAProtection(ctx, request); !errors.Is(err, ErrHASourceUnconfirmed) {
		t.Fatalf("protection was enabled without a confirmed source boot: %v", err)
	}
	_, err = admin.RoleAdd(ctx, "ha-policy-reader")
	check(err)
	for _, root := range []string{haProtectionPrefix, hostPresencePrefix} {
		scope := root + clusterID + "/"
		_, err = admin.RoleGrantPermission(ctx, "ha-policy-reader", scope, clientv3.GetPrefixRangeEnd(scope), clientv3.PermissionType(clientv3.PermRead))
		check(err)
	}
	_, err = admin.UserGrantRole(ctx, node.NodeID, "ha-policy-reader")
	check(err)
	readerConfig := config
	readerConfig.ClientCert = observer
	if _, err := openAuthorizedQuorum(ctx, readerConfig, true); !errors.Is(err, ErrMembershipAuthorization) {
		t.Fatalf("read-only credential was accepted as an administrator: %v", err)
	}
	client, err := openAuthorizedQuorum(ctx, readerConfig, false)
	check(err)
	defer client.Close()
	reader := newOwnershipStore(client.KV, config.ClusterID)
	absent, _, err := reader.readHAProtection(ctx, vm, haProtectionKey(vm))
	if err != nil || absent.Generation != 0 || absent.Plan != nil {
		t.Fatalf("the rejected approval left active protection: %+v, %v", absent, err)
	}
	if _, err := reader.changeHAProtection(ctx, request); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the observer could change HA protection: %v", err)
	}
	if _, err := client.Put(ctx, haProtectionKey(vm), "{}"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the policy read role could write to the registry: %v", err)
	}
	lease, err := admin.Grant(ctx, 90)
	check(err)
	defer admin.Revoke(context.Background(), lease.ID)
	otherBoot := node
	otherBoot.BootID = fixtureID(91)
	presence := hostPresenceKey(clusterID, node.NodeID)
	_, err = admin.Put(ctx, presence, string(quorumFixtureJSON(t, otherBoot)), clientv3.WithLease(lease.ID))
	check(err)
	if _, err := store.changeHAProtection(ctx, request); !errors.Is(err, ErrHASourceUnconfirmed) {
		t.Fatalf("the wrong boot authorized protection: %v", err)
	}
	_, err = admin.Put(ctx, presence, string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease.ID))
	check(err)

	type result struct {
		HAProtection
		err error
	}
	replies := make(chan result, 2)
	for range 2 {
		go func() {
			policy, err := store.changeHAProtection(ctx, request)
			replies <- result{HAProtection: policy, err: err}
		}()
	}
	first, repeated := <-replies, <-replies
	if first.err != nil || repeated.err != nil || first.Generation != 1 || !repeated.matches(first.HAProtection) {
		t.Fatalf("concurrent approval retries diverged: %+v, %+v", first, repeated)
	}
	listed, err := reader.listHAProtection(ctx, clusterID)
	if err != nil || len(listed) != 1 || !listed[0].matches(first.HAProtection) ||
		!slices.Equal(listed[0].Plan.Destinations, plan.Destinations) || listed[0].Plan.GuestUplinkSlots != plan.GuestUplinkSlots {
		t.Fatalf("the HA plan could not be discovered by a reader: %+v, %v", listed, err)
	}
	forged := plan
	forged.Destinations = []string{fixtureID(92)}
	changedRequest := request
	changedRequest.Plan = &forged
	if _, err := store.changeHAProtection(ctx, changedRequest); !errors.Is(err, ErrHAProtectionConflict) {
		t.Fatalf("a reused operation id changed the authorization: %v", err)
	}
	forged = plan
	forged.GuestUplinkSlots = 0
	if _, err := store.changeHAProtection(ctx, changedRequest); !errors.Is(err, ErrHAProtectionConflict) {
		t.Fatalf("a reused operation id removed the required guest uplink: %v", err)
	}

	disable := HAProtectionChange{VM: vm, OperationID: fixtureID(93), ExpectedGeneration: 1}
	disabled, err := store.changeHAProtection(ctx, disable)
	if err != nil || disabled.Plan != nil || disabled.Generation != 2 {
		t.Fatalf("unprotect did not commit a new generation: %+v, %v", disabled, err)
	}
	receipt, err := store.changeHAProtection(ctx, request)
	if err != nil || !receipt.matches(first.HAProtection) {
		t.Fatalf("the old approval receipt was lost: %+v, %v", receipt, err)
	}
	listed, err = reader.listHAProtection(ctx, clusterID)
	if err != nil || len(listed) != 0 {
		t.Fatalf("receipt recovery wrongly re-enabled the VM: %+v, %v", listed, err)
	}
	protectAgain := HAProtectionChange{VM: vm, OperationID: fixtureID(94), ExpectedGeneration: 2, Plan: &plan}
	_, err = store.changeHAProtection(ctx, protectAgain)
	check(err)
	move := Handoff{ID: fixtureID(95), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(88), BootID: fixtureID(96)}}
	_, err = store.Transfer(ctx, move, testFencer(func(context.Context, Handoff) (FenceProof, error) {
		return FenceProof{}, ErrFencingUnconfirmed
	}))
	if !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatal(err)
	}
	disable = HAProtectionChange{VM: vm, OperationID: fixtureID(97), ExpectedGeneration: 3}
	if _, err := store.changeHAProtection(ctx, disable); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("a policy revision changed while fencing was pending: %v", err)
	}
	if os.Getenv("BBHYPER_TEST_HA_PROTECTION_CLI") == "1" {
		testHAProtectionCLI(t, store, authority, observer, clusterID, node)
	}
	testHAProtectionPages(t, reader, admin, clusterID, plan)
}

func testHAProtectionCLI(t *testing.T, store *OwnershipStore, authority string, observer tls.Certificate, clusterID string, node NodeBoot) {
	t.Helper()
	compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if os.Geteuid() != 0 || !filepath.IsAbs(compute) || authority == "" {
		t.Fatal("the HA policy CLI fixture requires root and an absolute Compute path")
	}
	const agent = "/etc/bbhyper-agent"
	for _, directory := range []string{agent, hostQuorumObserverDir, hostQuorumAdminDir} {
		if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the fixture requires unused credential directories: %s (%v)", directory, err)
		}
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(directory) })
	}
	writeQuorumFixture(t, agent+"/agent-id", []byte(node.NodeID+"\n"))
	for _, name := range []string{"quorum.json", "ca.pem", "client.pem", "client-key.pem"} {
		raw, err := os.ReadFile(filepath.Join(authority, name))
		if err != nil {
			t.Fatal(err)
		}
		writeQuorumFixture(t, filepath.Join(hostQuorumAdminDir, name), raw)
		if name == "quorum.json" || name == "ca.pem" {
			writeQuorumFixture(t, filepath.Join(hostQuorumObserverDir, name), raw)
		}
		clear(raw)
	}
	key, err := x509.MarshalPKCS8PrivateKey(observer.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	writeQuorumFixture(t, filepath.Join(hostQuorumObserverDir, "client-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	writeQuorumFixture(t, filepath.Join(hostQuorumObserverDir, "client.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: observer.Certificate[0]}))
	vm := VM{ClusterID: clusterID, ID: fixtureID(98)}
	claim, err := store.Bootstrap(t.Context(), vm, node)
	if err != nil {
		t.Fatal(err)
	}
	volume := storage.VMVolumeRef{PoolGUID: "121", VolumeGUID: "343"}
	definition := quorumFixtureJSON(t, map[string]any{"version": 3, "id": vm.ID, "name": "Protected fixture",
		"vcpus": 1, "memoryMiB": 128, "diskGiB": 1, "ownership": claim, "zfsVolume": volume})
	run := func(input []byte, args ...string) HAProtection {
		t.Helper()
		raw, err := quorumFixtureCommand(t.Context(), input, compute, append([]string{"cluster-ha"}, args...)...)
		var result HAProtection
		if err != nil || json.Unmarshal(raw, &result) != nil {
			t.Fatalf("HA policy command %v failed: %v: %s", args, err, raw)
		}
		return result
	}
	protection := run(definition, "protect", "--operation", fixtureID(99), "--destination", fixtureID(88))
	if protection.Plan == nil || protection.Plan.Volume != volume || len(protection.Plan.DefinitionRevision) != 64 {
		t.Fatalf("the CLI did not bind the source data: %+v", protection)
	}
	if observed := run(nil, "protection", vm.ClusterID, vm.ID); !observed.matches(protection) {
		t.Fatalf("the observer's CLI did not recover the policy: %+v", observed)
	}
	presenceKey := hostPresenceKey(clusterID, node.NodeID)
	sourcePresence, err := store.kv.Get(t.Context(), presenceKey)
	if err != nil || len(sourcePresence.Kvs) != 1 {
		t.Fatalf("the CLI fixture source is missing: %v", err)
	}
	entry := sourcePresence.Kvs[0]
	if _, err := store.kv.Delete(t.Context(), presenceKey); err != nil {
		t.Fatal(err)
	}
	raw, err := quorumFixtureCommand(t.Context(), nil, compute, "cluster-ha", "outages", clusterID)
	var outages HAOutageSnapshot
	if err != nil || json.Unmarshal(raw, &outages) != nil || outages.QuorumRevision <= 0 ||
		len(outages.Outages) != 1 || !outages.Outages[0].Protection.matches(protection) ||
		len(outages.Outages[0].PresentDestinations) != 0 {
		t.Fatalf("the CLI did not report the outage for the expected VM: %v: %s", err, raw)
	}
	if _, err := store.kv.Put(t.Context(), presenceKey, string(entry.Value), clientv3.WithLease(clientv3.LeaseID(entry.Lease))); err != nil {
		t.Fatal(err)
	}
	if disabled := run(nil, "unprotect", "--operation", fixtureID(100), "--expect-generation", "1",
		"--cluster", vm.ClusterID, "--vm", vm.ID); disabled.Plan != nil || disabled.Generation != 2 {
		t.Fatalf("the CLI did not disable protection: %+v", disabled)
	}
	t.Log("administrator CLI stored, observed an outage, then disabled the protected VM after quorum validation")
}

func testHAProtectionPages(t *testing.T, reader *OwnershipStore, admin *clientv3.Client, clusterID string, source HAPlan) {
	t.Helper()
	for start := 1000; start < 1200; start += 100 {
		batch := make([]clientv3.Op, 0, 100)
		for i := start; i < start+100; i++ {
			vm := VM{ClusterID: clusterID, ID: fixtureID(i)}
			plan := source
			plan.Source.VM = vm
			policy := HAProtection{VM: vm, OperationID: fixtureID(i + 1000), Generation: 1, Plan: &plan}
			batch = append(batch, clientv3.OpPut(haProtectionKey(vm), string(quorumFixtureJSON(t, policy))))
		}
		if _, err := admin.Txn(t.Context()).Then(batch...).Commit(); err != nil {
			t.Fatal(err)
		}
	}
	found, err := reader.listHAProtection(t.Context(), clusterID)
	if err != nil || len(found) != 201 || found[1].VM.ID != fixtureID(1000) || found[200].VM.ID != fixtureID(1199) {
		t.Fatalf("HA policy paging did not return every active policy in order: %d %v", len(found), err)
	}
}
