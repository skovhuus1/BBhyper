package cluster

import (
	"context"
	"fmt"
	"slices"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type LiveMigrationHosts struct {
	Source       Claim
	Destinations map[string]NodeBoot
}

// ObserveLiveMigrationHosts reads the source owner and the requested host
// heartbeats at a single quorum revision. It does not reserve the VM or
// confirm CPU, storage or migration-network compatibility.
func (authority *LiveMigrationAuthority) ObserveLiveMigrationHosts(ctx context.Context, vmID, source string, destinations []string) (LiveMigrationHosts, error) {
	vm := VM{ClusterID: authority.scope.ClusterID, ID: vmID}
	if !vm.valid() || !uuidPattern.MatchString(source) {
		return LiveMigrationHosts{}, ErrOwnershipConflict
	}
	for _, destination := range destinations {
		if !uuidPattern.MatchString(destination) || destination == source {
			return LiveMigrationHosts{}, ErrOwnershipConflict
		}
	}
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	store := authority.store
	sourceKey := hostPresenceKey(vm.ClusterID, source)
	result, err := store.readLiveMigrationHostRanges(probe, clientv3.OpGet(vm.key()), clientv3.OpGet(sourceKey))
	if err != nil {
		return LiveMigrationHosts{}, err
	}
	current, _, err := decodeOwnership(vm, result.Responses[0].GetResponseRange().Kvs)
	if err != nil {
		return LiveMigrationHosts{}, err
	}
	if current.Claim.Owner.NodeID != source {
		return LiveMigrationHosts{}, ErrOwnershipConflict
	}
	if current.Pending != nil {
		return LiveMigrationHosts{}, ErrOwnershipInHandoff
	}
	active, _, err := decodeHostPresence(result.Responses[1].GetResponseRange().Kvs, sourceKey, source)
	if err != nil {
		return LiveMigrationHosts{}, err
	}
	if active != current.Claim.Owner {
		return LiveMigrationHosts{}, ErrLiveMigrationSourceBootUnconfirmed
	}
	view := LiveMigrationHosts{Source: current.Claim, Destinations: make(map[string]NodeBoot)}
	// Keep each transaction below etcd's operation limit. Subsequent
	// batches use the revision of the authoritative source observation.
	for batch := range slices.Chunk(destinations, 64) {
		keys := make([]string, len(batch))
		operations := make([]clientv3.Op, len(batch))
		for i, destination := range batch {
			keys[i] = hostPresenceKey(vm.ClusterID, destination)
			operations[i] = clientv3.OpGet(keys[i], clientv3.WithRev(result.Header.Revision))
		}
		observed, err := store.readLiveMigrationHostRanges(probe, operations...)
		if err != nil {
			return LiveMigrationHosts{}, err
		}
		for i, destination := range batch {
			boot, lease, err := decodeHostPresence(observed.Responses[i].GetResponseRange().Kvs, keys[i], destination)
			if err != nil {
				return LiveMigrationHosts{}, err
			}
			if lease != clientv3.NoLease {
				view.Destinations[destination] = boot
			}
		}
	}
	return view, nil
}

func (s *OwnershipStore) readLiveMigrationHostRanges(ctx context.Context, operations ...clientv3.Op) (*clientv3.TxnResponse, error) {
	result, err := s.kv.Txn(ctx).Then(operations...).Commit()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision <= 0 ||
		len(result.Responses) != len(operations) {
		return nil, ErrConsensusIdentity
	}
	for _, response := range result.Responses {
		if response.GetResponseRange() == nil {
			return nil, ErrConsensusIdentity
		}
	}
	return result, nil
}
