package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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
	seal        QuorumRecoveryHold
	sealRecord  *mvccpb.KeyValue
	archived    []ArchivedQuorumClaim
	archiveKeys map[string]*mvccpb.KeyValue
	activated   map[string]recoveryCatalogWriter
	staged      map[string]*mvccpb.KeyValue
	revision    int64
}

func (s *OwnershipStore) recoveryCatalog(ctx context.Context, clusterID string) (recoveryCatalog, error) {
	empty := recoveryCatalog{}
	if !uuidPattern.MatchString(clusterID) {
		return empty, ErrOwnershipConflict
	}
	seal, revision, err := s.recoveryActivationKV(ctx, clusterRecoverySeal(clusterID), 0)
	if err != nil {
		return empty, err
	}
	scope := recoveryCatalog{sealRecord: seal, revision: revision, archiveKeys: make(map[string]*mvccpb.KeyValue),
		activated: make(map[string]recoveryCatalogWriter), staged: make(map[string]*mvccpb.KeyValue)}
	if seal == nil || len(seal.Value) > 1024 || json.Unmarshal(seal.Value, &scope.seal) != nil ||
		!recoveredSealValid(scope.seal, clusterID, s.clusterID) {
		return empty, ErrOwnershipRecoveryHeld
	}
	prefix := ownershipPrefix + clusterID + "/"
	archived := make(map[string]ArchivedQuorumClaim)
	originals := make(map[string]recoveryOriginal)
	_, err = s.recoveryRange(ctx, prefix, revision, func(kv *mvccpb.KeyValue) error {
		id := strings.TrimPrefix(string(kv.Key), prefix)
		if kv.Lease != 0 || kv.ModRevision <= 0 {
			return ErrQuorumRecoverySnapshot
		}
		if id == clusterRecoverySealName {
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
		if vmID, staged := strings.CutPrefix(id, recoveryOriginalPath); staged {
			old, err := decodeRecoveryOriginal(kv, VM{ClusterID: clusterID, ID: vmID})
			if err != nil || scope.seal.Finalizing == "" {
				return ErrQuorumRecoverySnapshot
			}
			originals[vmID] = old
			return nil
		}
		vm := VM{ClusterID: clusterID, ID: id}
		var item clusterRecoveryRecord
		if len(kv.Value) <= 16<<10 && json.Unmarshal(kv.Value, &item) == nil && item.Version == 1 && item.Claim.valid(vm) {
			archived[id], scope.archiveKeys[id] = item.Claim, kv
			return nil
		}
		if _, _, err := decodeOwnership(vm, []*mvccpb.KeyValue{kv}); err != nil || scope.seal.Finalizing == "" {
			return ErrQuorumRecoverySnapshot
		}
		scope.staged[id] = kv
		return nil
	})
	if err != nil {
		return empty, err
	}
	if len(originals) != len(scope.staged) || len(archived)+len(originals) != scope.seal.Claims {
		return empty, ErrQuorumRecoverySnapshot
	}
	for id, old := range originals {
		current, staged := scope.staged[id]
		writer, present := scope.activated[id]
		if !staged || !present || !compareRecoveryStandardRecord(current, writer.activation) {
			return empty, ErrQuorumRecoverySnapshot
		}
		archived[id] = old.Record.Claim
	}
	for id, writer := range scope.activated {
		old, found := archived[id]
		if !found || !writer.activation.valid(old.Ownership.Claim.VM, scope.seal) ||
			writer.activation.Previous != old.Ownership.Claim {
			return empty, ErrQuorumRecoverySnapshot
		}
	}
	for _, item := range archived {
		scope.archived = append(scope.archived, item)
	}
	slices.SortFunc(scope.archived, func(a, b ArchivedQuorumClaim) int {
		return strings.Compare(a.Ownership.Claim.VM.ID, b.Ownership.Claim.VM.ID)
	})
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
