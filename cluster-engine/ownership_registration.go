package cluster

import (
	"context"
	"encoding/json"
	"errors"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func (s *OwnershipStore) registrationBoot(ctx context.Context, vm VM, nodeID string) (NodeBoot, clientv3.LeaseID, error) {
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	boot, lease, err := readHostPresence(probe, s.kv, s.clusterID, hostPresenceKey(vm.ClusterID, nodeID), nodeID)
	if err != nil {
		return NodeBoot{}, 0, err
	}
	if lease == clientv3.NoLease {
		return NodeBoot{}, 0, ErrLiveMigrationSourceBootUnconfirmed
	}
	return boot, lease, nil
}

func (s *OwnershipStore) checkInitialOwner(ctx context.Context, claim Claim) (bool, error) {
	current, err := s.Observe(ctx, claim.VM)
	if errors.Is(err, ErrOwnershipMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if current.Claim != claim || current.Pending != nil || current.Fenced != nil {
		return false, ErrOwnershipConflict
	}
	return true, nil
}

func (s *OwnershipStore) registerInitialOwner(ctx context.Context, claim Claim, protect func() error) error {
	boot, lease, err := s.registrationBoot(ctx, claim.VM, claim.Owner.NodeID)
	if err != nil {
		return err
	}
	if boot != claim.Owner {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	exists, err := s.checkInitialOwner(ctx, claim)
	if err != nil {
		return err
	}
	if err := protect(); err != nil || exists {
		return err
	}
	// A replaced or expired heartbeat must not authorize the old boot after
	// the local configuration has been protected.
	key := hostPresenceKey(claim.VM.ClusterID, claim.Owner.NodeID)
	heartbeat, _ := json.Marshal(boot)
	created, err := s.write(ctx, Ownership{Claim: claim}, 0,
		clientv3.Compare(clientv3.LeaseValue(key), "=", int64(lease)),
		clientv3.Compare(clientv3.Value(key), "=", string(heartbeat)))
	if err != nil || created {
		return err
	}
	exists, err = s.checkInitialOwner(ctx, claim)
	if err != nil {
		return err
	}
	if !exists {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	return nil
}
