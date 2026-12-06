//go:build linux

package cluster

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"os"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestNativeLiveMigrationQuorumAuthority(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires three disposable etcd voters")
	}
	trust, identity, options, caDER, observerIdentity, signingKey := ownershipTestCertificatesWithSigner(t)
	defer clear(signingKey)
	store, _, _, _, administrator, _ := startOwnershipTestCluster(t, binary, trust, identity, options, caDER, observerIdentity)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	scope := LiveMigrationQuorumScope{ClusterID: fixtureID(1)}
	foreign := LiveMigrationQuorumScope{ClusterID: fixtureID(3)}
	source := NodeBoot{NodeID: fixtureID(23), BootID: fixtureID(24)}
	destination := NodeBoot{NodeID: fixtureID(25), BootID: fixtureID(26)}
	vm := VM{ClusterID: scope.ClusterID, ID: fixtureID(22)}
	otherVM := VM{ClusterID: foreign.ClusterID, ID: vm.ID}
	claim, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	otherClaim, err := store.Bootstrap(ctx, otherVM, source)
	if err != nil {
		t.Fatal(err)
	}
	operation := Handoff{ID: fixtureID(27), Previous: claim, Destination: destination, LiveMigration: true}

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	csr, key, err := NewLiveMigrationQuorumRequest(scope)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	if _, err := SignLiveMigrationQuorumRequest(foreign, csr, ca, signingKey); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("signed an identity for another BBHyper cluster: %v", err)
	}
	certificate, err := SignLiveMigrationQuorumRequest(scope, csr, ca, signingKey)
	if err != nil {
		t.Fatal(err)
	}
	writer := administrator
	writer.ClientCert, err = tls.X509KeyPair(certificate, key)
	if err != nil {
		t.Fatal(err)
	}
	rejectOpen := func(config OwnershipConnection, expected error) {
		t.Helper()
		if _, closeClient, err := OpenLiveMigrationAuthority(ctx, scope, config); !errors.Is(err, expected) {
			if closeClient != nil {
				_ = closeClient()
			}
			t.Fatalf("opened an invalid authority or got the wrong error: %v", err)
		}
	}
	rejectOpen(writer, ErrLiveMigrationAuthority)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("granted access on an etcd cluster without authorization: %v", err)
	}
	adminClient, err := newQuorumClient(administrator)
	if err != nil {
		t.Fatal(err)
	}
	defer adminClient.Close()
	enableMembershipAuthorization(t, adminClient)
	rejectOpen(administrator, ErrLiveMigrationAuthority)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatal(err)
	}
	presencePrefix := hostPresencePrefix + scope.ClusterID + "/"
	if _, err := adminClient.RoleRevokePermission(ctx, scope.Principal(), presencePrefix, clientv3.GetPrefixRangeEnd(presencePrefix)); err != nil {
		t.Fatal(err)
	}
	rejectOpen(writer, rpctypes.ErrPermissionDenied)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatalf("adding heartbeat read access to an existing role failed: %v", err)
	}
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatalf("grant replay: %v", err)
	}
	wrongCluster := writer
	wrongCluster.ClusterID ^= 1 << 63
	rejectOpen(wrongCluster, ErrConsensusIdentity)

	authority, closeAuthority, err := OpenLiveMigrationAuthority(ctx, scope, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAuthority()
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, foreign.ClusterID, nil); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("quorum accepted a host that does not own the VM: %v", err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, []string{source.NodeID}); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the source appeared as its own destination: %v", err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, nil); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("quorum reported a source with no heartbeat: %v", err)
	}
	otherOperation := operation
	otherOperation.Previous = otherClaim
	if err := authority.ReserveLiveMigration(ctx, otherOperation); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the authority accepted a VM in another cluster: %v", err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("a new migration accepted an unconfirmed source boot: %v", err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, source)
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationTargetBootUnconfirmed) {
		t.Fatalf("a new migration accepted an unconfirmed destination boot: %v", err)
	}
	replacement := destination
	replacement.BootID = fixtureID(28)
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	unregistered := VM{ClusterID: scope.ClusterID, ID: fixtureID(515)}
	confirm := func(received Claim) error {
		if received != (Claim{VM: unregistered, Owner: source, Generation: 1}) {
			t.Fatalf("the host received a different initial claim: %+v", received)
		}
		return nil
	}
	lost := errors.New("host protection reply lost")
	if _, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, func(received Claim) error {
		_ = confirm(received)
		return lost
	}); !errors.Is(err, lost) {
		t.Fatalf("lost host reply did not stop registration: %v", err)
	}
	if _, err := authority.VMOwner(ctx, unregistered.ID); !errors.Is(err, ErrOwnershipMissing) {
		t.Fatalf("quorum published an owner before confirmation: %v", err)
	}
	first, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, confirm)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, confirm)
	if err != nil || replayed != first {
		t.Fatalf("a repeated registration changed the owner: %+v, %v", replayed, err)
	}
	if _, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, destination.NodeID, func(Claim) error {
		t.Fatal("management tried to displace an existing owner")
		return nil
	}); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("registration could change the current owner: %v", err)
	}
	foreignNode := NodeBoot{NodeID: fixtureID(506), BootID: fixtureID(507)}
	publishTestLiveMigrationPresence(t, ctx, adminClient, foreign.ClusterID, foreignNode)
	var candidates []string
	for i := 600; i < 669; i++ {
		candidates = append(candidates, fixtureID(i))
	}
	candidates = append(candidates, foreignNode.NodeID, destination.NodeID)
	reader := &migrationSnapshotKV{KV: authority.store.kv, after: func() {
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, replacement)
	}}
	snapshot := &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(reader, writer.ClusterID)}
	hostView, err := snapshot.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, candidates)
	if err != nil || reader.reads != 3 || hostView.Source != claim || len(hostView.Destinations) != 1 ||
		hostView.Destinations[destination.NodeID] != destination {
		t.Fatalf("wrong host observations across batches: %+v, %v", hostView, err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationTargetBootUnconfirmed) {
		t.Fatalf("a new migration accepted a different destination boot: %v", err)
	}
	destinationLease := publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	state, err := authority.store.readLiveMigration(ctx, operation)
	if err != nil || state.ownership.Claim != claim || state.ownership.Pending != nil || state.recordRevision != 0 {
		t.Fatalf("an unconfirmed host changed VM ownership: %+v, %v", state, err)
	}
	checks, err := authority.store.compareLiveMigrationHosts(ctx, operation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adminClient.Revoke(ctx, destinationLease); err != nil {
		t.Fatal(err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	state.ownership.Pending = &operation
	if err := authority.store.writeLiveMigration(ctx, state, operation, liveMigrationReserved, checks...); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a newer lease reused an old read in the reservation transaction: %v", err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, candidates); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("quorum offered destinations while a handoff was reserved: %v", err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, replacement)
	if err := authority.ReserveLiveMigration(ctx, operation); err != nil {
		t.Fatalf("a stored reservation could not be retrieved after losing the original destination lease: %v", err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	if err := authority.SealLiveMigrationCutover(ctx, operation, func(_ context.Context, handoff Handoff) error {
		if handoff != operation {
			t.Fatal("cutover ran for another operation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	retired := testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		return FenceProof{Handoff: handoff, Evidence: "live-source-retired:abcde0123456789fabcde0123456789f"}, nil
	})
	owner, err := authority.CommitLiveMigration(ctx, operation, retired)
	if err != nil || owner != operation.nextClaim() {
		t.Fatalf("committed owner = %+v, %v", owner, err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the former owner remained authorized: %v", err)
	}
	if err := store.Authorize(ctx, owner); err != nil {
		t.Fatalf("the new owner was not authorized: %v", err)
	}

	writerClient, err := newQuorumClient(writer)
	if err != nil {
		t.Fatal(err)
	}
	defer writerClient.Close()
	for _, key := range []string{otherVM.key(), liveMigrationPrefix + foreign.ClusterID + "/test",
		hostPresenceKey(foreign.ClusterID, destination.NodeID), "/bbhyper/v1/unrelated/test"} {
		if _, err := writerClient.Get(ctx, key); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can read outside its scope at %s: %v", key, err)
		}
		if _, err := writerClient.Put(ctx, key, "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can write outside its scope at %s: %v", key, err)
		}
	}
	presenceKey := hostPresenceKey(scope.ClusterID, source.NodeID)
	if _, err := writerClient.Get(ctx, presenceKey); err != nil {
		t.Fatalf("writer cannot observe its own cluster's host heartbeat: %v", err)
	}
	if _, err := writerClient.Put(ctx, presenceKey, "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("writer can impersonate a host heartbeat: %v", err)
	}
	if _, err := writerClient.AuthStatus(ctx); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("writer can use an administrative API: %v", err)
	}
	observer := administrator
	observer.ClientCert = observerIdentity
	observerClient, err := newQuorumClient(observer)
	if err != nil {
		t.Fatal(err)
	}
	defer observerClient.Close()
	if _, err := observerClient.Get(ctx, vm.key()); err != nil {
		t.Fatalf("observer cannot read ownership: %v", err)
	}
	if _, err := observerClient.Put(ctx, vm.key(), "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("observer can modify ownership: %v", err)
	}
	if _, err := adminClient.RoleGrantPermission(ctx, scope.Principal(), otherVM.key(), "", clientv3.PermissionType(clientv3.PermRead)); err != nil {
		t.Fatal(err)
	}
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("provisioning accepted an existing role with excess privileges: %v", err)
	}
}

type migrationSnapshotKV struct {
	clientv3.KV
	reads int
	after func()
}

func (kv *migrationSnapshotKV) Txn(ctx context.Context) clientv3.Txn {
	kv.reads++
	txn := kv.KV.Txn(ctx)
	if kv.reads != 2 {
		return txn
	}
	return migrationSnapshotTxn{Txn: txn, after: kv.after}
}

type migrationSnapshotTxn struct {
	clientv3.Txn
	after func()
}

func (txn migrationSnapshotTxn) Then(operations ...clientv3.Op) clientv3.Txn {
	txn.Txn = txn.Txn.Then(operations...)
	return txn
}

func (txn migrationSnapshotTxn) Commit() (*clientv3.TxnResponse, error) {
	result, err := txn.Txn.Commit()
	if err == nil {
		txn.after()
	}
	return result, err
}
