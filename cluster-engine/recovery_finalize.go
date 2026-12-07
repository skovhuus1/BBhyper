package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const recoveryOriginalPath = "_recovery_original/"
const recoveryHistoryPrefix = "/bbhyper/v1/recovery-history/"
const recoveryFinishedPrefix = "/bbhyper/v1/recovery-finished/"

var ErrQuorumRecoveryFinalizing = errors.New("quorum recovery is transitioning to normal ownership")

type RecoveryFinalization struct {
	Version       int       `json:"version"`
	ClusterID     string    `json:"clusterId"`
	ArchiveSHA256 string    `json:"archiveSha256"`
	TargetEtcd    uint64    `json:"targetEtcdClusterId,string"`
	OperationID   string    `json:"operationId"`
	ReceiptID     string    `json:"isolationReceiptId"`
	State         string    `json:"state"`
	VMs           int       `json:"vms"`
	CompletedAt   time.Time `json:"completedAt,omitzero"`
}

type recoveryOriginal struct {
	Revision int64                 `json:"revision"`
	Record   clusterRecoveryRecord `json:"record"`
}

type recoveryHistory struct {
	Version int      `json:"version"`
	VM      VM       `json:"vm"`
	Retired []string `json:"retiredWriters"`
}

func recoveryOriginalPrefix(clusterID string) string {
	return ownershipPrefix + clusterID + "/" + recoveryOriginalPath
}

func recoveryOriginalKey(vm VM) string { return recoveryOriginalPrefix(vm.ClusterID) + vm.ID }

func decodeRecoveryOriginal(kv *mvccpb.KeyValue, vm VM) (recoveryOriginal, error) {
	var old recoveryOriginal
	if kv.ModRevision <= 0 || kv.Lease != 0 || len(kv.Value) > 20<<10 ||
		json.Unmarshal(kv.Value, &old) != nil || old.Revision <= 0 || old.Revision >= kv.ModRevision ||
		old.Record.Version != 1 || !old.Record.Claim.valid(vm) {
		return recoveryOriginal{}, ErrQuorumRecoverySnapshot
	}
	return old, nil
}

func recoveryRetiredWriters(old ArchivedQuorumClaim, writer RecoveryActivation) []string {
	prior := append(old.physicalWriters(), writer.RetiredWriters...)
	slices.Sort(prior)
	return slices.Compact(prior)
}

func (writer RecoveryActivation) standardOwnership() Ownership {
	activation := writer.request()
	handoff := Handoff{ID: activation.ReceiptID, Previous: activation.Previous, Destination: writer.Claim.Owner}
	evidence := "quorum-recovery:" + activation.ReceiptID
	if writer.LastRestart != (RecoveryRestart{}) {
		handoff = Handoff{ID: writer.LastRestart.ID, Previous: writer.LastRestart.From, Destination: writer.Claim.Owner}
		evidence = "quorum-restart:" + writer.LastRestart.IsolationReceipt
	}
	return Ownership{Claim: writer.Claim, Fenced: &FenceProof{Handoff: handoff, Evidence: evidence}}
}

func (s *OwnershipStore) finalizedRecovery(ctx context.Context, clusterID, operation string) (RecoveryFinalization, bool, error) {
	kv, _, err := s.recoveryActivationKV(ctx, recoveryFinishedPrefix+clusterID, 0)
	if err != nil || kv == nil {
		return RecoveryFinalization{}, false, err
	}
	var saved RecoveryFinalization
	if json.Unmarshal(kv.Value, &saved) != nil || saved.Version != 1 || saved.ClusterID != clusterID ||
		saved.TargetEtcd != s.clusterID || saved.OperationID != operation || !uuidPattern.MatchString(saved.ReceiptID) ||
		!validRecoveryDigest(saved.ArchiveSHA256) || saved.State != "finalized" || saved.VMs < 0 || saved.CompletedAt.IsZero() {
		return RecoveryFinalization{}, false, ErrQuorumRecoveryFinalizing
	}
	return saved, true, nil
}

func (s *OwnershipStore) finalizeRecovery(ctx context.Context, clusterID string, node NodeBoot, operation, receiptID string,
	apply bool, verify func(context.Context, []RecoveryWriter) error) (RecoveryFinalization, error) {
	if !uuidPattern.MatchString(clusterID) || !node.valid() || !uuidPattern.MatchString(operation) ||
		!uuidPattern.MatchString(receiptID) || apply && verify == nil {
		return RecoveryFinalization{}, ErrQuorumRecoveryFinalizing
	}
	if saved, done, err := s.finalizedRecovery(ctx, clusterID, operation); err != nil || done {
		return saved, err
	}
	catalog, proofs, err := s.recoveryFinalizationPlan(ctx, clusterID, operation)
	if err != nil {
		if apply {
			err = s.thawUnreadyRecovery(ctx, catalog, operation, err)
		}
		return RecoveryFinalization{}, err
	}
	isolation, receiptKV, err := s.finalizationIsolation(ctx, catalog, node, receiptID)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	receipt := RecoveryFinalization{Version: 1, ClusterID: clusterID, ArchiveSHA256: catalog.seal.ArchiveSHA256,
		TargetEtcd: s.clusterID, OperationID: operation, ReceiptID: receiptID, State: "ready", VMs: len(catalog.archived)}
	if !apply {
		return receipt, nil
	}
	if catalog.seal.Finalizing == "" {
		if err := verify(ctx, isolation.Inventory.RetiredWriters); err != nil {
			return RecoveryFinalization{}, err
		}
		catalog, proofs, err = s.freezeRecovery(ctx, catalog, operation, isolation, receiptKV)
		if err != nil {
			return RecoveryFinalization{}, err
		}
	}
	const batch = 12
	var pending []ArchivedQuorumClaim
	for _, archived := range catalog.archived {
		if catalog.staged[archived.Ownership.Claim.VM.ID] == nil {
			pending = append(pending, archived)
		}
	}
	for offset := 0; offset < len(pending); offset += batch {
		if err := s.stageRecoveryOwners(ctx, catalog, proofs, pending[offset:min(offset+batch, len(pending))]); err != nil {
			return RecoveryFinalization{}, err
		}
	}
	catalog, _, err = s.recoveryFinalizationPlan(ctx, clusterID, operation)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	if len(catalog.staged) != len(catalog.archived) || catalog.seal.Finalizing != operation {
		return RecoveryFinalization{}, ErrQuorumRecoveryFinalizing
	}
	isolation, receiptKV, err = s.finalizationIsolation(ctx, catalog, node, receiptID)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	if err := verify(ctx, isolation.Inventory.RetiredWriters); err != nil {
		return RecoveryFinalization{}, err
	}
	if !time.Now().Before(isolation.ExpiresAt) {
		return RecoveryFinalization{}, ErrQuorumRecoveryIsolation
	}
	receipt.State, receipt.CompletedAt = "finalized", time.Now().UTC()
	return s.publishFinalizedRecovery(ctx, catalog, receipt, receiptKV)
}

func (s *OwnershipStore) recoveryFinalizationPlan(ctx context.Context, clusterID, operation string) (recoveryCatalog, map[string]recoveryVerificationEntry, error) {
	catalog, err := s.recoveryCatalog(ctx, clusterID)
	if err != nil {
		return catalog, nil, err
	}
	if catalog.seal.Finalizing != "" && catalog.seal.Finalizing != operation {
		return catalog, nil, ErrQuorumRecoveryFinalizing
	}
	proofs, err := s.recoveryVerifications(ctx, catalog)
	if err != nil {
		return catalog, nil, err
	}
	for _, entry := range catalog.archived {
		id := entry.Ownership.Claim.VM.ID
		writer, present := catalog.activated[id]
		if !present || writer.activation.RestartHold != (RecoveryRestart{}) ||
			!proofs[id].proof.matches(catalog.seal, writer.activation, writer.revision) ||
			!writer.activation.standardOwnership().valid(entry.Ownership.Claim.VM) ||
			!validPriorWriters(recoveryRetiredWriters(entry, writer.activation)) {
			return catalog, nil, fmt.Errorf("%w: VM %s does not have a verified active writer", ErrQuorumRecoveryVerification, id)
		}
	}
	return catalog, proofs, nil
}

func (s *OwnershipStore) finalizationIsolation(ctx context.Context, catalog recoveryCatalog, node NodeBoot, id string) (QuorumIsolationReceipt, *mvccpb.KeyValue, error) {
	key := recoveryIsolationPrefix + catalog.seal.ClusterID + "/" + id
	kv, _, err := s.recoveryActivationKV(ctx, key, catalog.revision)
	if err != nil {
		return QuorumIsolationReceipt{}, nil, err
	}
	if kv == nil {
		return QuorumIsolationReceipt{}, nil, ErrQuorumRecoveryIsolation
	}
	receipt, err := activationIsolationReceipt(kv.Value, id, node, catalog.seal, recoveryIsolationTarget{}, time.Now())
	if err != nil {
		return QuorumIsolationReceipt{}, nil, err
	}
	if _, err := recoveryIsolationForCatalog(catalog, receipt.Inventory); err != nil {
		return QuorumIsolationReceipt{}, nil, err
	}
	return receipt, kv, nil
}

func (s *OwnershipStore) freezeRecovery(ctx context.Context, catalog recoveryCatalog, operation string, isolation QuorumIsolationReceipt,
	receiptKV *mvccpb.KeyValue) (recoveryCatalog, map[string]recoveryVerificationEntry, error) {
	empty := recoveryCatalog{}
	frozen := catalog.seal
	frozen.Version, frozen.Finalizing = 2, operation
	key := string(catalog.sealRecord.Key)
	value, err := json.Marshal(frozen)
	if err != nil {
		return empty, nil, err
	}
	if !time.Now().Before(isolation.ExpiresAt) {
		return empty, nil, ErrQuorumRecoveryIsolation
	}
	result, err := s.recoveryTxn(ctx, []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(key), "=", catalog.sealRecord.ModRevision),
		clientv3.Compare(clientv3.ModRevision(string(receiptKV.Key)), "=", receiptKV.ModRevision),
	}, []clientv3.Op{clientv3.OpPut(key, string(value))}, []clientv3.Op{clientv3.OpGet(key)})
	if err != nil {
		return empty, nil, err
	}
	if !result.Succeeded && !recoveryTxnValueEquals(result, 0, value) {
		return empty, nil, ErrQuorumRecoveryFinalizing
	}
	// A writer or verification could have changed immediately before the seal
	// was frozen. Recheck all proofs before staging any normal ownership.
	fresh, proofs, err := s.recoveryFinalizationPlan(ctx, frozen.ClusterID, operation)
	return fresh, proofs, s.thawUnreadyRecovery(ctx, fresh, operation, err)
}

// A crash immediately after freezing can leave the cluster waiting on a
// verification that raced with the freeze. With no staged records, return to
// the original seal so owners can publish their updated verifications.
func (s *OwnershipStore) thawUnreadyRecovery(ctx context.Context, catalog recoveryCatalog, operation string, cause error) error {
	if !errors.Is(cause, ErrQuorumRecoveryVerification) || catalog.seal.Finalizing != operation || len(catalog.staged) != 0 {
		return cause
	}
	live := catalog.seal
	live.Version, live.Finalizing = 1, ""
	value, err := json.Marshal(live)
	if err != nil {
		return errors.Join(cause, err)
	}
	key := string(catalog.sealRecord.Key)
	_, err = s.recoveryTxn(ctx, []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(key), "=", catalog.sealRecord.ModRevision),
		clientv3.Compare(clientv3.Version(recoveryOriginalPrefix(live.ClusterID)), "=", 0).WithPrefix(),
	}, []clientv3.Op{clientv3.OpPut(key, string(value))}, nil)
	return errors.Join(cause, err)
}

func (s *OwnershipStore) stageRecoveryOwners(ctx context.Context, catalog recoveryCatalog, proofs map[string]recoveryVerificationEntry, batch []ArchivedQuorumClaim) error {
	checks := []clientv3.Cmp{clientv3.Compare(clientv3.ModRevision(string(catalog.sealRecord.Key)), "=", catalog.sealRecord.ModRevision)}
	var writes []clientv3.Op
	for _, archived := range batch {
		vm := archived.Ownership.Claim.VM
		old := catalog.archiveKeys[vm.ID]
		writer := catalog.activated[vm.ID]
		originalKey, historyKey := recoveryOriginalKey(vm), recoveryHistoryPrefix+vm.ClusterID+"/"+vm.ID
		proof := proofs[vm.ID]
		original := recoveryOriginal{Revision: old.ModRevision, Record: clusterRecoveryRecord{Version: 1, Claim: archived}}
		history := recoveryHistory{Version: 1, VM: vm, Retired: recoveryRetiredWriters(archived, writer.activation)}
		if !validPriorWriters(history.Retired) {
			return ErrQuorumRecoverySnapshot
		}
		checks = append(checks,
			clientv3.Compare(clientv3.ModRevision(vm.key()), "=", old.ModRevision),
			clientv3.Compare(clientv3.ModRevision(recoveredWriterKey(vm)), "=", writer.revision),
			clientv3.Compare(clientv3.ModRevision(recoveryVerificationPath(vm.ClusterID)+vm.ID), "=", proof.revision),
			clientv3.Compare(clientv3.Version(originalKey), "=", 0),
			clientv3.Compare(clientv3.Version(historyKey), "=", 0),
		)
		for _, record := range []struct {
			key string
			row any
		}{{originalKey, original}, {historyKey, history}, {vm.key(), writer.activation.standardOwnership()}} {
			value, err := json.Marshal(record.row)
			if err != nil {
				return err
			}
			writes = append(writes, clientv3.OpPut(record.key, string(value)))
		}
	}
	result, err := s.recoveryTxn(ctx, checks, writes, nil)
	if err != nil {
		return err
	}
	if !result.Succeeded {
		return ErrQuorumRecoveryFinalizing
	}
	return nil
}

func (s *OwnershipStore) publishFinalizedRecovery(ctx context.Context, catalog recoveryCatalog, receipt RecoveryFinalization, receiptKV *mvccpb.KeyValue) (RecoveryFinalization, error) {
	key := recoveryFinishedPrefix + receipt.ClusterID
	sealKey := string(catalog.sealRecord.Key)
	value, err := json.Marshal(receipt)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	changes := []clientv3.Op{
		clientv3.OpPut(key, string(value)), clientv3.OpDelete(sealKey),
		clientv3.OpDelete(recoveryOriginalPrefix(receipt.ClusterID), clientv3.WithPrefix()),
		clientv3.OpDelete(ownershipPrefix+receipt.ClusterID+"/"+recoveredWriterPath, clientv3.WithPrefix()),
	}
	result, err := s.recoveryTxn(ctx, []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(sealKey), "=", catalog.sealRecord.ModRevision),
		clientv3.Compare(clientv3.ModRevision(string(receiptKV.Key)), "=", receiptKV.ModRevision),
		clientv3.Compare(clientv3.Version(key), "=", 0),
	}, changes, nil)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	if result.Succeeded {
		return receipt, nil
	}
	if saved, done, err := s.finalizedRecovery(ctx, receipt.ClusterID, receipt.OperationID); err != nil || done {
		return saved, err
	}
	return RecoveryFinalization{}, ErrQuorumRecoveryFinalizing
}

func compareRecoveryStandardRecord(kv *mvccpb.KeyValue, writer RecoveryActivation) bool {
	expected, err := json.Marshal(writer.standardOwnership())
	return err == nil && bytes.Equal(expected, kv.Value)
}
