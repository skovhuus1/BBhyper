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
	otherOperation := operation
	otherOperation.Previous = otherClaim
	if err := authority.ReserveLiveMigration(ctx, otherOperation); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the authority accepted a VM in another cluster: %v", err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); err != nil {
		t.Fatal(err)
	}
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
	for _, key := range []string{otherVM.key(), liveMigrationPrefix + foreign.ClusterID + "/test", "/bbhyper/v1/unrelated/test"} {
		if _, err := writerClient.Get(ctx, key); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can read outside its scope at %s: %v", key, err)
		}
		if _, err := writerClient.Put(ctx, key, "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can write outside its scope at %s: %v", key, err)
		}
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
