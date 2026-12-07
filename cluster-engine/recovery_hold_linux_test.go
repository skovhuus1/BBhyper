//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testNativeQuorumRecoveryHold(t *testing.T, ctx context.Context, etcd, node, digest string,
	evidence ArchivedQuorumState, claim Claim, retired VM) {
	t.Helper()
	trust, identity, clientTLS, _, _ := ownershipTestCertificates(t)
	nodes := []membershipTestNode{newMembershipTestNode(t, 11), newMembershipTestNode(t, 12), newMembershipTestNode(t, 13)}
	config := OwnershipConnection{ClusterID: 1, Trust: trust, ClientCert: identity}
	for _, member := range nodes {
		config.Endpoints = append(config.Endpoints, member.clientURL())
		member.start(t, etcd, clientTLS, nodes, "new")
	}
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	membership, err := admin.MemberList(ctx)
	if err != nil || membership.Header == nil || membership.Header.ClusterId == evidence.EtcdCluster {
		t.Fatalf("the hold needs a separately bootstrapped quorum: %+v, %v", membership, err)
	}
	config.ClusterID = membership.Header.ClusterId
	store := newOwnershipStore(admin.KV, config.ClusterID)
	if _, err := holdQuorumRecovery(ctx, config, node, digest, evidence); !errors.Is(err, ErrMembershipAuthorization) {
		t.Fatalf("an unauthenticated quorum imported archived claims: %v", err)
	}
	enableMembershipAuthorization(t, admin)
	wrongTarget := config
	wrongTarget.ClusterID = evidence.EtcdCluster
	if _, err := holdQuorumRecovery(ctx, wrongTarget, node, digest, evidence); !errors.Is(err, ErrQuorumRecoveryTarget) {
		t.Fatalf("the original quorum was accepted as the target: %v", err)
	}
	if _, err := store.Bootstrap(ctx, retired, claim.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := holdQuorumRecovery(ctx, config, node, digest, evidence); !errors.Is(err, ErrQuorumRecoveryTarget) {
		t.Fatalf("archive import was allowed over active ownership: %v", err)
	}
	if _, err := admin.Delete(ctx, retired.key()); err != nil {
		t.Fatal(err)
	}

	held, err := holdQuorumRecovery(ctx, config, node, digest, evidence)
	if err != nil || !held.Complete || held.Claims != 1 || held.TargetEtcd != config.ClusterID {
		t.Fatalf("import archive into the new quorum: %+v, %v", held, err)
	}
	replayed, err := holdQuorumRecovery(ctx, config, node, digest, evidence)
	if err != nil || replayed != held {
		t.Fatalf("replaying the same recoverable archive changed the result: %+v, %v", replayed, err)
	}
	otherDigest := strings.Repeat("0", 64)
	if otherDigest == digest {
		otherDigest = strings.Repeat("1", 64)
	}
	if _, err := holdQuorumRecovery(ctx, config, node, otherDigest, evidence); !errors.Is(err, ErrQuorumRecoveryTarget) {
		t.Fatalf("different archive reused an existing hold: %v", err)
	}

	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("archived owner could start against the new quorum: %v", err)
	}
	if _, err := store.Bootstrap(ctx, retired, claim.Owner); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("missing archived VM could gain ownership before reconciliation: %v", err)
	}
	move := Handoff{ID: fixtureID(529), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(530), BootID: fixtureID(531)}}
	fenceCalled := false
	_, err = store.Transfer(ctx, move, testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		fenceCalled = true
		return FenceProof{Handoff: move, Evidence: "unexpected fencing"}, nil
	}))
	if !errors.Is(err, ErrOwnershipRecoveryHeld) || fenceCalled {
		t.Fatalf("archive hold allowed handoff or attempted fencing: %v, %t", err, fenceCalled)
	}
	record, err := admin.Get(ctx, claim.VM.key())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := decodeOwnership(claim.VM, record.Kvs); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the archived evidence could be read as an active legacy ownership record: %v", err)
	}

	// Model an interruption after the evidence was written and before the
	// receipt was marked complete. A retry must reuse the existing evidence.
	incomplete := held
	incomplete.Complete = false
	if _, err := admin.Put(ctx, clusterRecoverySeal(held.ClusterID), string(quorumFixtureJSON(t, incomplete))); err != nil {
		t.Fatal(err)
	}
	resumed, err := holdQuorumRecovery(ctx, config, node, digest, evidence)
	if err != nil || resumed != held {
		t.Fatalf("resuming an interrupted archive hold lost evidence: %+v, %v", resumed, err)
	}
	after, err := admin.Get(ctx, claim.VM.key())
	if err != nil || len(after.Kvs) != 1 || after.Kvs[0].ModRevision != record.Kvs[0].ModRevision {
		t.Fatalf("resuming rewrote archived evidence: %+v, %v", after, err)
	}

	recoverySnapshot := filepath.Join(t.TempDir(), "recovery-quorum.db")
	file, err := os.OpenFile(recoverySnapshot, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(writeQuorumSnapshot(ctx, config, file), file.Close()); err != nil {
		t.Fatal(err)
	}
	configJSON, err := json.Marshal(hostOwnershipConfig{ClusterID: held.ClusterID, EtcdClusterID: config.ClusterID, Endpoints: config.Endpoints})
	if err != nil {
		t.Fatal(err)
	}
	heldEvidence, err := ReadArchivedQuorumState(ctx, recoverySnapshot, configJSON)
	if err != nil || len(heldEvidence.Claims) != 1 || heldEvidence.Claims[0].Ownership.Claim != claim {
		t.Fatalf("a backup taken during recovery lost the original claim: %+v, %v", heldEvidence, err)
	}
	if report, err := store.recoveryReadiness(ctx, held.ClusterID); err != nil || len(report.VMs) != 1 ||
		report.VMs[0].State != "awaiting-recovery" || report.VMs[0].ArchivedWriter != claim || report.Verified != 0 {
		t.Fatalf("an unregistered VM was reported ready: %+v, %v", report, err)
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_OWNERSHIP_HELD_OK")
	activated, inventory, verify := testNativeQuorumIsolation(t, ctx, store, held, claim)
	if _, _, err := store.recoveryFinalizationPlan(ctx, held.ClusterID, fixtureID(691)); !errors.Is(err, ErrQuorumRecoveryVerification) {
		t.Fatalf("an unverified writer could reach cutover: %v", err)
	}
	testNativeRecoveryReadiness(t, ctx, store, activated)
	testNativeRecoveryRange(t, ctx, store)
	activatedSnapshot := filepath.Join(t.TempDir(), "activated-quorum.db")
	file, err = os.OpenFile(activatedSnapshot, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(writeQuorumSnapshot(ctx, config, file), file.Close()); err != nil {
		t.Fatal(err)
	}
	currentEvidence, err := ReadArchivedQuorumState(ctx, activatedSnapshot, configJSON)
	if err != nil || len(currentEvidence.Claims) != 1 {
		t.Fatalf("recovered writer is missing from the next quorum snapshot: %+v, %v", currentEvidence, err)
	}
	recordAfterTakeover := currentEvidence.Claims[0]
	current := recordAfterTakeover.Ownership
	if current.Claim != activated.Claim || current.Fenced == nil || current.Fenced.Handoff.Previous != activated.LastTakeover.Previous ||
		!slices.Contains(recordAfterTakeover.PriorWriters, claim.Owner.NodeID) ||
		!slices.Contains(recordAfterTakeover.PriorWriters, activated.LastTakeover.Previous.Owner.NodeID) {
		t.Fatalf("the next quorum snapshot lost the recovered owner or the prior writer: %+v", current)
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_WRITER_SNAPSHOT_OK")
	testNativeRecoveryFinalization(t, ctx, store, config, claim, activated, inventory, verify)
}
