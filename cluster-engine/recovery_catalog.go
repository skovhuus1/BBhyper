package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

type recoveryCatalogWriter struct {
	activation RecoveryActivation
	revision   int64
}

type recoveryCatalog struct {
	seal       QuorumRecoveryHold
	sealRecord *mvccpb.KeyValue
	archived   []ArchivedQuorumClaim
	activated  map[string]recoveryCatalogWriter
	revision   int64
}

func (s *OwnershipStore) recoveryCatalog(ctx context.Context, clusterID string) (recoveryCatalog, error) {
	if !uuidPattern.MatchString(clusterID) {
		return recoveryCatalog{}, ErrOwnershipConflict
	}
	scope := recoveryCatalog{activated: make(map[string]recoveryCatalogWriter)}
	prefix := ownershipPrefix + clusterID + "/"
	revision, err := s.recoveryRange(ctx, prefix, 0, func(kv *mvccpb.KeyValue) error {
		id := strings.TrimPrefix(string(kv.Key), prefix)
		if kv.Lease != 0 || kv.ModRevision <= 0 {
			return ErrQuorumRecoverySnapshot
		}
		if id == clusterRecoverySealName {
			if len(kv.Value) > 1024 || json.Unmarshal(kv.Value, &scope.seal) != nil {
				return ErrQuorumRecoverySnapshot
			}
			scope.sealRecord = kv
			return nil
		}
		if vmID, recovered := strings.CutPrefix(id, recoveredWriterPath); recovered {
			var writer RecoveryActivation
			if !uuidPattern.MatchString(vmID) || len(kv.Value) > 16<<10 || json.Unmarshal(kv.Value, &writer) != nil {
				return ErrQuorumRecoverySnapshot
			}
			scope.activated[vmID] = recoveryCatalogWriter{activation: writer, revision: kv.ModRevision}
			return nil
		}
		var archived clusterRecoveryRecord
		if len(kv.Value) > 16<<10 || json.Unmarshal(kv.Value, &archived) != nil ||
			archived.Version != 1 || !archived.Claim.valid(VM{ClusterID: clusterID, ID: id}) {
			return ErrQuorumRecoverySnapshot
		}
		scope.archived = append(scope.archived, archived.Claim)
		return nil
	})
	if err != nil {
		return recoveryCatalog{}, err
	}
	if scope.sealRecord == nil || !recoveredSealValid(scope.seal, clusterID, s.clusterID) ||
		len(scope.archived) != scope.seal.Claims {
		return recoveryCatalog{}, ErrOwnershipRecoveryHeld
	}
	matched := 0
	for _, item := range scope.archived {
		previous := item.Ownership.Claim
		if writer, ok := scope.activated[previous.VM.ID]; ok {
			if !writer.activation.valid(previous.VM, scope.seal) || writer.activation.Previous != previous {
				return recoveryCatalog{}, ErrQuorumRecoverySnapshot
			}
			matched++
		}
	}
	if matched != len(scope.activated) {
		return recoveryCatalog{}, ErrQuorumRecoverySnapshot
	}
	scope.revision = revision
	return scope, nil
}

// recoveryRange scans a single MVCC revision with bounded requests even for a
// large inventory. The first linearizable response pins all subsequent reads.
func (s *OwnershipStore) recoveryRange(ctx context.Context, prefix string, revision int64, visit func(*mvccpb.KeyValue) error) (int64, error) {
	start, end := prefix, clientv3.GetPrefixRangeEnd(prefix)
	for {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		result, err := s.kv.Get(probe, start, clientv3.WithRange(end), clientv3.WithLimit(128), clientv3.WithRev(revision))
		cancel()
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision <= 0 {
			return 0, ErrConsensusIdentity
		}
		if revision == 0 {
			revision = result.Header.Revision
		}
		for _, kv := range result.Kvs {
			if kv == nil || !strings.HasPrefix(string(kv.Key), prefix) || string(kv.Key) < start || kv.ModRevision > revision {
				return 0, ErrQuorumRecoverySnapshot
			}
			if err := visit(kv); err != nil {
				return 0, err
			}
			start = string(kv.Key) + "\x00"
		}
		if !result.More {
			return revision, nil
		}
		if len(result.Kvs) == 0 {
			return 0, ErrQuorumRecoverySnapshot
		}
	}
}
