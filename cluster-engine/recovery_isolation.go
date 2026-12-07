package cluster

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const recoveryIsolationPrefix = "/bbhyper/v1/recovery-isolation/"
const recoveryIsolationValidity = 5 * time.Minute

var ErrQuorumRecoveryIsolation = errors.New("quorum recovery could not confirm isolation of the previous disk writers")

type RecoveryWriter struct {
	NodeID     string `json:"nodeId"`
	SystemUUID string `json:"systemUuid"`
}

// RecoveryWriterInventory is supplied from independently maintained storage
// access records. A backup can establish a minimum set, never its completeness.
type RecoveryWriterInventory struct {
	Version                   int              `json:"version"`
	ClusterID                 string           `json:"clusterId"`
	ArchiveSHA256             string           `json:"archiveSha256"`
	SourceEtcd                uint64           `json:"sourceEtcdClusterId,string"`
	TargetEtcd                uint64           `json:"targetEtcdClusterId,string"`
	StorageIsolationReference string           `json:"storageIsolationReference"`
	RetiredWriters            []RecoveryWriter `json:"retiredWriters"`
}

type QuorumIsolationReceipt struct {
	OperationID     string                  `json:"operationId"`
	Inspector       NodeBoot                `json:"inspector"`
	Inventory       RecoveryWriterInventory `json:"inventory"`
	InventorySHA256 string                  `json:"inventorySha256"`
	VerifiedAt      time.Time               `json:"verifiedAt"`
	ExpiresAt       time.Time               `json:"expiresAt"`
}

func normalizeRecoveryWriterInventory(input RecoveryWriterInventory, inspector NodeBoot) (RecoveryWriterInventory, error) {
	digest, err := hex.DecodeString(input.ArchiveSHA256)
	ref := strings.TrimSpace(input.StorageIsolationReference)
	if input.Version != 1 || !inspector.valid() || !uuidPattern.MatchString(input.ClusterID) ||
		len(digest) != sha256.Size || err != nil || hex.EncodeToString(digest) != input.ArchiveSHA256 ||
		input.SourceEtcd == 0 || input.TargetEtcd == 0 || input.SourceEtcd == input.TargetEtcd ||
		ref == "" || ref != input.StorageIsolationReference || len(ref) > 256 || strings.ContainsFunc(ref, unicode.IsControl) ||
		len(input.RetiredWriters) == 0 || len(input.RetiredWriters) > 256 {
		return RecoveryWriterInventory{}, ErrQuorumRecoveryIsolation
	}
	input.RetiredWriters = slices.Clone(input.RetiredWriters)
	slices.SortFunc(input.RetiredWriters, func(a, b RecoveryWriter) int {
		return strings.Compare(a.NodeID, b.NodeID)
	})
	systems := make(map[string]bool, len(input.RetiredWriters))
	var lastNode string
	for _, writer := range input.RetiredWriters {
		if !uuidPattern.MatchString(writer.NodeID) || !uuidPattern.MatchString(writer.SystemUUID) ||
			writer.SystemUUID == "00000000-0000-0000-0000-000000000000" || writer.SystemUUID == "ffffffff-ffff-ffff-ffff-ffffffffffff" ||
			writer.NodeID == inspector.NodeID || writer.NodeID == lastNode || systems[writer.SystemUUID] {
			return RecoveryWriterInventory{}, ErrQuorumRecoveryIsolation
		}
		lastNode = writer.NodeID
		systems[writer.SystemUUID] = true
	}
	return input, nil
}

func (record clusterRecoveryRecord) physicalWriters() []string {
	claim := record.Claim
	ownership := claim.Ownership
	required := append(slices.Clone(claim.PriorWriters), ownership.Claim.Owner.NodeID)
	if ownership.Pending != nil {
		required = append(required, ownership.Pending.Destination.NodeID)
	}
	if ownership.Fenced != nil {
		required = append(required, ownership.Fenced.Handoff.Previous.Owner.NodeID)
	}
	return required
}

func (s *OwnershipStore) recoveryIsolationInventory(ctx context.Context, inventory RecoveryWriterInventory) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	prefix := ownershipPrefix + inventory.ClusterID + "/"
	response, err := s.kv.Get(ctx, prefix, clientv3.WithPrefix())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if response.Header == nil || response.Header.ClusterId != s.clusterID || inventory.TargetEtcd != s.clusterID {
		return nil, ErrConsensusIdentity
	}
	known := make(map[string]bool, len(inventory.RetiredWriters))
	for _, writer := range inventory.RetiredWriters {
		known[writer.NodeID] = true
	}

	var rawSeal []byte
	var seal QuorumRecoveryHold
	records := 0
	claims := make(map[string]Claim)
	writers := make(map[string]RecoveryActivation)
	for _, kv := range response.Kvs {
		if kv.Lease != 0 {
			return nil, ErrQuorumRecoveryIsolation
		}
		if string(kv.Key) == clusterRecoverySeal(inventory.ClusterID) {
			if len(kv.Value) > 1024 || json.Unmarshal(kv.Value, &seal) != nil {
				return nil, ErrQuorumRecoveryIsolation
			}
			rawSeal = kv.Value
			continue
		}
		id := strings.TrimPrefix(string(kv.Key), prefix)
		if vmID, recovered := strings.CutPrefix(id, recoveredWriterPath); recovered {
			var writer RecoveryActivation
			if !uuidPattern.MatchString(vmID) || len(kv.Value) > 8192 || json.Unmarshal(kv.Value, &writer) != nil {
				return nil, ErrQuorumRecoveryIsolation
			}
			writers[vmID] = writer
			continue
		}
		var record clusterRecoveryRecord
		vm := VM{ClusterID: inventory.ClusterID, ID: id}
		if len(kv.Value) > 16<<10 || json.Unmarshal(kv.Value, &record) != nil ||
			record.Version != 1 || !record.Claim.valid(vm) {
			return nil, ErrQuorumRecoveryIsolation
		}
		ownership := record.Claim.Ownership
		for _, node := range record.physicalWriters() {
			if !known[node] {
				return nil, fmt.Errorf("%w: node %s is missing from the independent writer inventory", ErrQuorumRecoveryIsolation, node)
			}
		}
		claims[id] = ownership.Claim
		records++
	}
	if !seal.Complete || seal.Version != 1 || seal.ClusterID != inventory.ClusterID ||
		seal.ArchiveSHA256 != inventory.ArchiveSHA256 || seal.SourceEtcd != inventory.SourceEtcd ||
		seal.TargetEtcd != inventory.TargetEtcd || seal.Claims != records {
		return nil, ErrOwnershipRecoveryHeld
	}
	for id, writer := range writers {
		// A VM already recovered into the new quorum is not an old
		// storage writer. Its original owner was checked with the archive.
		if !writer.valid(VM{ClusterID: inventory.ClusterID, ID: id}, seal) || writer.Previous != claims[id] {
			return nil, ErrQuorumRecoveryIsolation
		}
	}
	return rawSeal, nil
}

func (s *OwnershipStore) attestQuorumIsolation(ctx context.Context, input RecoveryWriterInventory, inspector NodeBoot,
	operation string, verify func(context.Context, []RecoveryWriter) error) (QuorumIsolationReceipt, error) {
	inventory, err := normalizeRecoveryWriterInventory(input, inspector)
	if err != nil || !uuidPattern.MatchString(operation) || verify == nil {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	seal, err := s.recoveryIsolationInventory(ctx, inventory)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	body, err := json.Marshal(inventory)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	if err := verify(ctx, inventory.RetiredWriters); err != nil {
		return QuorumIsolationReceipt{}, err
	}
	now := time.Now().UTC()
	digest := sha256.Sum256(body)
	receipt := QuorumIsolationReceipt{OperationID: operation, Inspector: inspector, Inventory: inventory,
		InventorySHA256: hex.EncodeToString(digest[:]), VerifiedAt: now, ExpiresAt: now.Add(recoveryIsolationValidity)}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	key := recoveryIsolationPrefix + inventory.ClusterID + "/" + operation
	sealKey := clusterRecoverySeal(inventory.ClusterID)
	txn, err := s.recoveryTxn(ctx,
		[]clientv3.Cmp{clientv3.Compare(clientv3.Value(sealKey), "=", string(seal)),
			clientv3.Compare(clientv3.Version(key), "=", 0)},
		[]clientv3.Op{clientv3.OpPut(key, string(raw))},
		[]clientv3.Op{clientv3.OpGet(sealKey), clientv3.OpGet(key)})
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	if txn.Succeeded {
		return receipt, nil
	}
	// A repeated operation cannot extend its original time window or replace
	// the observed inventory. A new check requires a fresh operation ID.
	if len(txn.Responses) != 2 || !recoveryTxnValueEquals(txn, 0, seal) {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	observed := txn.Responses[1].GetResponseRange()
	var saved QuorumIsolationReceipt
	if observed == nil || len(observed.Kvs) != 1 || observed.Kvs[0].Lease != 0 ||
		json.Unmarshal(observed.Kvs[0].Value, &saved) != nil || saved.OperationID != operation ||
		saved.Inspector != inspector || saved.InventorySHA256 != receipt.InventorySHA256 ||
		saved.VerifiedAt.After(now) || !now.Before(saved.ExpiresAt) || !saved.ExpiresAt.Equal(saved.VerifiedAt.Add(recoveryIsolationValidity)) {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	prior, err := json.Marshal(saved.Inventory)
	if err != nil || !bytes.Equal(prior, body) {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	return saved, nil
}
