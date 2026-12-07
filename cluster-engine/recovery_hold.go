package cluster

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const clusterRecoverySealName = "_archive_recovery"

var ErrOwnershipRecoveryHeld = errors.New("quorum ownership is held for disaster recovery")
var ErrQuorumRecoveryTarget = errors.New("quorum recovery requires a separate, authenticated quorum with an empty ownership namespace")
var ErrQuorumRecoverySnapshot = errors.New("quorum snapshot contains unsupported or inconsistent ownership data")

type ArchivedQuorumState struct {
	ClusterID    string                `json:"clusterId"`
	EtcdCluster  uint64                `json:"sourceEtcdClusterId,string"`
	LastRevision int64                 `json:"lastOwnershipRevision"`
	Claims       []ArchivedQuorumClaim `json:"claims"`
}

type ArchivedQuorumClaim struct {
	Revision     int64     `json:"revision"`
	Ownership    Ownership `json:"ownership"`
	PriorWriters []string  `json:"priorWriters,omitempty"`
}

func (record ArchivedQuorumClaim) valid(vm VM) bool {
	return record.Revision > 0 && record.Ownership.valid(vm) && validPriorWriters(record.PriorWriters)
}

func validPriorWriters(writers []string) bool {
	if len(writers) > 256 {
		return false
	}
	previous := ""
	for _, id := range writers {
		if !uuidPattern.MatchString(id) || id <= previous {
			return false
		}
		previous = id
	}
	return true
}

type QuorumRecoveryHold struct {
	Version       int    `json:"version"`
	ClusterID     string `json:"clusterId"`
	ArchiveSHA256 string `json:"archiveSha256"`
	SourceNode    string `json:"sourceNode"`
	SourceEtcd    uint64 `json:"sourceEtcdClusterId,string"`
	TargetEtcd    uint64 `json:"targetEtcdClusterId,string"`
	Claims        int    `json:"claims"`
	Complete      bool   `json:"complete"`
	Finalizing    string `json:"finalizing,omitempty"`
}

type clusterRecoveryRecord struct {
	Version int                 `json:"recoveryVersion"`
	Claim   ArchivedQuorumClaim `json:"archivedClaim"`
}

func clusterRecoverySeal(clusterID string) string {
	return ownershipPrefix + clusterID + "/" + clusterRecoverySealName
}

// The seal and all evidence are persistent, never attached to a lease. An
// operator can retry the same import after interruption. The evidence cannot
// be mistaken for an active Ownership record, including by older binaries.
func (s *OwnershipStore) importQuorumRecovery(ctx context.Context, plan QuorumRecoveryHold, claims []ArchivedQuorumClaim) (QuorumRecoveryHold, error) {
	sum, err := hex.DecodeString(plan.ArchiveSHA256)
	if err != nil || len(sum) != 32 || !uuidPattern.MatchString(plan.ClusterID) ||
		!uuidPattern.MatchString(plan.SourceNode) || plan.SourceEtcd == 0 || plan.TargetEtcd != s.clusterID ||
		plan.SourceEtcd == plan.TargetEtcd || plan.Claims != len(claims) || plan.Version != 1 || plan.Complete {
		return QuorumRecoveryHold{}, ErrQuorumRecoveryTarget
	}
	var lastID string
	for _, record := range claims {
		vm := record.Ownership.Claim.VM
		if vm.ClusterID != plan.ClusterID || lastID >= vm.ID || !record.valid(vm) {
			return QuorumRecoveryHold{}, ErrQuorumRecoverySnapshot
		}
		lastID = vm.ID
	}

	key := clusterRecoverySeal(plan.ClusterID)
	inProgress, err := json.Marshal(plan)
	if err != nil {
		return QuorumRecoveryHold{}, err
	}
	plan.Complete = true
	complete, err := json.Marshal(plan)
	if err != nil {
		return QuorumRecoveryHold{}, err
	}

	// Reserve the namespace before inserting batches. The same transaction
	// excludes new ownership writes racing with recovery initialization.
	result, err := s.recoveryTxn(ctx,
		[]clientv3.Cmp{clientv3.Compare(clientv3.Version(ownershipPrefix), "=", 0).WithPrefix()},
		[]clientv3.Op{clientv3.OpPut(key, string(inProgress))},
		[]clientv3.Op{clientv3.OpGet(key)})
	if err != nil {
		return QuorumRecoveryHold{}, err
	}
	if !result.Succeeded && !recoveryTxnValueEquals(result, 0, inProgress) && !recoveryTxnValueEquals(result, 0, complete) {
		return QuorumRecoveryHold{}, ErrQuorumRecoveryTarget
	}

	const batchSize = 32
	for start := 0; start < len(claims); start += batchSize {
		if err := s.importQuorumRecoveryBatch(ctx, key, string(inProgress), claims[start:min(start+batchSize, len(claims))]); err != nil {
			return QuorumRecoveryHold{}, err
		}
	}
	result, err = s.recoveryTxn(ctx,
		[]clientv3.Cmp{clientv3.Compare(clientv3.Value(key), "=", string(inProgress))},
		[]clientv3.Op{clientv3.OpPut(key, string(complete))},
		[]clientv3.Op{clientv3.OpGet(key)})
	if err != nil {
		return QuorumRecoveryHold{}, err
	}
	if !result.Succeeded && !recoveryTxnValueEquals(result, 0, complete) {
		return QuorumRecoveryHold{}, ErrQuorumRecoveryTarget
	}
	return plan, nil
}

func (s *OwnershipStore) importQuorumRecoveryBatch(ctx context.Context, seal, plan string, batch []ArchivedQuorumClaim) error {
	checks := []clientv3.Cmp{clientv3.Compare(clientv3.Value(seal), "=", plan)}
	puts := make([]clientv3.Op, 0, len(batch))
	gets := make([]clientv3.Op, 0, len(batch))
	values := make([][]byte, 0, len(batch))
	for _, record := range batch {
		key := record.Ownership.Claim.VM.key()
		value, err := json.Marshal(clusterRecoveryRecord{Version: 1, Claim: record})
		if err != nil {
			return err
		}
		checks = append(checks, clientv3.Compare(clientv3.Version(key), "=", 0))
		puts = append(puts, clientv3.OpPut(key, string(value)))
		gets = append(gets, clientv3.OpGet(key))
		values = append(values, value)
	}
	result, err := s.recoveryTxn(ctx, checks, puts, gets)
	if err != nil {
		return err
	}
	if result.Succeeded {
		return nil
	}
	for i, value := range values {
		if !recoveryTxnValueEquals(result, i, value) {
			return ErrQuorumRecoveryTarget
		}
	}
	return nil
}

func (s *OwnershipStore) recoveryTxn(ctx context.Context, checks []clientv3.Cmp, success, failure []clientv3.Op) (*clientv3.TxnResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reply, err := s.kv.Txn(ctx).If(checks...).Then(success...).Else(failure...).Commit()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if reply.Header == nil || reply.Header.ClusterId != s.clusterID {
		return nil, ErrConsensusIdentity
	}
	return reply, nil
}

func recoveryTxnValueEquals(result *clientv3.TxnResponse, i int, value []byte) bool {
	if i >= len(result.Responses) {
		return false
	}
	read := result.Responses[i].GetResponseRange()
	return read != nil && len(read.Kvs) == 1 && read.Kvs[0].Lease == 0 && bytes.Equal(read.Kvs[0].Value, value)
}
