//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func testNativeRecoveryFinalization(t *testing.T, ctx context.Context, store *OwnershipStore, config OwnershipConnection,
	former Claim, writer RecoveryActivation, inventory RecoveryWriterInventory, verify func(context.Context, []RecoveryWriter) error) {
	t.Helper()
	clusterID, node := writer.Claim.VM.ClusterID, writer.Claim.Owner
	const total = 14
	seedNativeRecoveryFinalizationBatch(t, ctx, store, former, writer, total-1)
	operation, receiptID := fixtureID(691), fixtureID(692)
	isolation, err := store.attestQuorumIsolation(ctx, inventory, node, receiptID, verify)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := store.finalizeRecovery(ctx, clusterID, node, operation, receiptID, false, nil)
	if err != nil || preview.State != "ready" || preview.VMs != total {
		t.Fatalf("preview rejected a verified VM: %+v, %v", preview, err)
	}
	if err := store.Authorize(ctx, writer.Claim); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("preview opened the cluster to normal ownership: %v", err)
	}
	scope, currentProofs, err := store.recoveryFinalizationPlan(ctx, clusterID, operation)
	if err != nil {
		t.Fatal(err)
	}
	// Advance an owner's revision immediately before the freeze, then model
	// interruption before the command could revalidate its cached catalogue.
	priorProof := currentProofs[writer.Claim.VM.ID].proof
	pause := RecoveryRestartRequest{Expected: writer.Claim, Node: node, Operation: fixtureID(699),
		DefinitionSHA256: priorProof.DefinitionRevision, Disk: writer.Disk}
	for _, phase := range []RecoveryRestartPhase{RecoveryRestartPrepare, RecoveryRestartCancel} {
		if _, err := store.recoverRestart(ctx, phase, pause, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	abandoned := scope.seal
	abandoned.Version, abandoned.Finalizing = 2, operation
	if _, err := store.kv.Put(ctx, string(scope.sealRecord.Key), string(quorumFixtureJSON(t, abandoned))); err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalizeRecovery(ctx, clusterID, node, operation, receiptID, true, verify); !errors.Is(err, ErrQuorumRecoveryVerification) {
		t.Fatalf("restart of an unready frozen plan: %v", err)
	}
	if refreshed, err := store.verifyRecoveryVM(ctx, RecoveryVMVerification{
		Writer: writer.Claim, Disk: writer.Disk, DefinitionRevision: priorProof.DefinitionRevision,
	}); err != nil || refreshed.WriterRevision <= priorProof.WriterRevision {
		t.Fatalf("a stale freeze prevented a new verification: %+v, %v", refreshed, err)
	}
	scope, _, err = store.recoveryFinalizationPlan(ctx, clusterID, operation)
	if err != nil || scope.seal.Finalizing != "" {
		t.Fatalf("an unready cutover with no staged rows remained frozen: %+v, %v", scope.seal, err)
	}
	_, receiptKV, err := store.finalizationIsolation(ctx, scope, node, receiptID)
	if err != nil {
		t.Fatal(err)
	}
	scope, proofs, err := store.freezeRecovery(ctx, scope, operation, isolation, receiptKV)
	if err != nil {
		t.Fatal(err)
	}
	first := []ArchivedQuorumClaim{scope.archived[0]}
	if first[0].Ownership.Claim.VM != former.VM {
		t.Fatalf("expected the first batch to contain the original fixture VM: %+v", first)
	}
	if err := store.stageRecoveryOwners(ctx, scope, proofs, first); err != nil {
		t.Fatal(err)
	}

	// Model an interruption after a staged normal record, before seal removal.
	report, err := store.recoveryReadiness(ctx, clusterID)
	if err != nil || report.Finalizing != operation || report.Staged != 1 || report.Verified != total {
		t.Fatalf("staging the normal record lost recovery evidence: %+v, %v", report, err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, writer.Claim); err != nil {
		t.Fatalf("the verified owner cannot start a VM during cutover: %v", err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, former); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("staging let the former owner regain write access: %v", err)
	}
	if err := store.Authorize(ctx, writer.Claim); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("staging exposed normal ownership before the commit: %v", err)
	}
	if _, err := store.recoverRestart(ctx, RecoveryRestartPrepare, RecoveryRestartRequest{
		Expected: writer.Claim, Node: node, Operation: fixtureID(693), DefinitionSHA256: inventory.ArchiveSHA256, Disk: writer.Disk,
	}, true, nil); !errors.Is(err, ErrQuorumRecoveryFinalizing) {
		t.Fatalf("a writer could change while staging: %v", err)
	}
	if _, err := store.finalizeRecovery(ctx, clusterID, node, fixtureID(694), receiptID, true, verify); !errors.Is(err, ErrQuorumRecoveryFinalizing) {
		t.Fatalf("a competing operation reused the frozen plan: %v", err)
	}
	checkSnapshot := func(expected Claim) {
		t.Helper()
		snapshot := filepath.Join(t.TempDir(), "checkpoint.db")
		file, err := os.OpenFile(snapshot, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(writeQuorumSnapshot(ctx, config, file), file.Close()); err != nil {
			t.Fatal(err)
		}
		configJSON := quorumFixtureJSON(t, hostOwnershipConfig{ClusterID: clusterID, EtcdClusterID: config.ClusterID})
		archive, err := ReadArchivedQuorumState(ctx, snapshot, configJSON)
		if err != nil || len(archive.Claims) != total || archive.Claims[0].Ownership.Claim != expected ||
			!slices.Contains(archive.Claims[0].PriorWriters, former.Owner.NodeID) ||
			!slices.Contains(archive.Claims[0].PriorWriters, writer.LastTakeover.Previous.Owner.NodeID) {
			t.Fatalf("snapshot lost the writer or retired hardware at cutover: %+v, %v", archive, err)
		}
	}
	checkSnapshot(writer.Claim)
	expired := isolation
	expired.VerifiedAt = time.Now().UTC().Add(-10 * time.Minute)
	expired.ExpiresAt = expired.VerifiedAt.Add(recoveryIsolationValidity)
	if _, err := store.kv.Put(ctx, string(receiptKV.Key), string(quorumFixtureJSON(t, expired))); err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalizeRecovery(ctx, clusterID, node, operation, receiptID, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("an expired approval released the seal: %v", err)
	}
	fresh := fixtureID(695)
	if _, err := store.attestQuorumIsolation(ctx, inventory, node, fresh, verify); err != nil {
		t.Fatalf("a fresh release check could not read staged evidence: %v", err)
	}
	release, err := store.finalizeRecovery(ctx, clusterID, node, operation, fresh, true, verify)
	if err != nil || release.State != "finalized" || release.ReceiptID != fresh || release.VMs != total {
		t.Fatalf("resume and publish normal ownership: %+v, %v", release, err)
	}
	if repeat, err := store.finalizeRecovery(ctx, clusterID, node, operation, receiptID, true, verify); err != nil || repeat != release {
		t.Fatalf("retry changed the completed cutover receipt: %+v, %v", repeat, err)
	}
	if err := store.Authorize(ctx, writer.Claim); err != nil {
		t.Fatalf("normal ownership does not recognize the verified boot: %v", err)
	}
	if err := store.Authorize(ctx, former); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("normal ownership recognized the retired boot: %v", err)
	}
	checkSnapshot(writer.Claim)
	move := Handoff{ID: fixtureID(696), Previous: writer.Claim, Destination: NodeBoot{NodeID: fixtureID(697), BootID: fixtureID(698)}}
	dest, err := store.Transfer(ctx, move, testFencer(func(_ context.Context, actual Handoff) (FenceProof, error) {
		return FenceProof{Handoff: actual, Evidence: "native test of ordinary handoff after finalization"}, nil
	}))
	if err != nil || dest != move.nextClaim() {
		t.Fatalf("normal fenced migration is unavailable after cutover: %+v, %v", dest, err)
	}
	checkSnapshot(dest)
	t.Log("BBHYPER_QUORUM_RECOVERY_NORMAL_OWNERSHIP_RESUMED_OK")
	t.Log("BBHYPER_QUORUM_RECOVERY_STAGED_MULTIPLE_BATCHES_OK")
}

func seedNativeRecoveryFinalizationBatch(t *testing.T, ctx context.Context, store *OwnershipStore,
	old Claim, exemplar RecoveryActivation, count int) {
	t.Helper()
	catalog, err := store.recoveryCatalog(ctx, old.VM.ClusterID)
	if err != nil {
		t.Fatal(err)
	}
	seal := catalog.seal
	seal.Claims += count
	var claims []RecoveryVMVerification
	changes := []clientv3.Op{clientv3.OpPut(string(catalog.sealRecord.Key), string(quorumFixtureJSON(t, seal)))}
	var writers []clientv3.Op
	for i := 0; i < count; i++ {
		previous := old
		previous.VM.ID = fixtureID(710 + i)
		archive := clusterRecoveryRecord{Version: 1, Claim: ArchivedQuorumClaim{
			Revision: 3, Ownership: Ownership{Claim: previous},
		}}
		request := RecoveryActivationRequest{Previous: previous, Destination: exemplar.Claim.Owner, ReceiptID: fixtureID(740 + i),
			VMArchiveSHA256: strings.Repeat("3", 64), Disk: RecoveryDisk{LocalDiskIdentity: strings.Repeat("4", 64)}}
		writer := RecoveryActivation{Version: 1, RecoveryArchive: seal.ArchiveSHA256, EtcdClusterID: seal.TargetEtcd,
			Previous: previous, Claim: request.Claim(), ReceiptID: request.ReceiptID, VMArchiveSHA256: request.VMArchiveSHA256, Disk: request.Disk}
		changes = append(changes, clientv3.OpPut(previous.VM.key(), string(quorumFixtureJSON(t, archive))))
		writers = append(writers, clientv3.OpPut(recoveredWriterKey(previous.VM), string(quorumFixtureJSON(t, writer))))
		claims = append(claims, RecoveryVMVerification{Writer: writer.Claim, Disk: writer.Disk, DefinitionRevision: strings.Repeat("5", 64)})
	}
	for _, phase := range [][]clientv3.Op{changes, writers} {
		if _, err := store.recoveryTxn(ctx, nil, phase, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, claim := range claims {
		if _, err := store.verifyRecoveryVM(ctx, claim); err != nil {
			t.Fatal(err)
		}
	}
}
