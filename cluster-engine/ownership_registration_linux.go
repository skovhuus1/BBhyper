//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// RegisterHostVMOwnership records the first owner using the local administrative
// identity, bound to the same quorum as the enrolled host. The local definition
// must require that exact claim before quorum can grant it.
func RegisterHostVMOwnership(ctx context.Context, claim Claim, protect func() error) error {
	if os.Geteuid() != 0 || !claim.Valid() || claim.Generation != 1 || protect == nil {
		return ErrOwnershipConflict
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, claim.Owner.NodeID, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	observer, err := readHostOwnership(hostQuorumObserverDir, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	read, closeObserver, err := OpenOwnershipStore(ctx, observer)
	if err != nil {
		return err
	}
	defer closeObserver()
	if _, err := read.Observe(ctx, claim.VM); err != nil && !errors.Is(err, ErrOwnershipMissing) {
		return err
	}
	client, err := openAuthorizedQuorum(ctx, config, true)
	if err != nil {
		return err
	}
	defer client.Close()
	return newOwnershipStore(client, config.ClusterID).registerInitialOwner(ctx, claim, protect)
}

func (s *OwnershipStore) registerInitialOwner(ctx context.Context, claim Claim, protect func() error) error {
	key := hostPresenceKey(claim.VM.ClusterID, claim.Owner.NodeID)
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	boot, lease, err := readHostPresence(probe, s.kv, s.clusterID, key, claim.Owner.NodeID)
	if err != nil {
		return err
	}
	if boot != claim.Owner || lease == clientv3.NoLease {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	current, err := s.Observe(ctx, claim.VM)
	switch {
	case err == nil:
		if !initialOwnerMatches(current, claim) {
			return ErrOwnershipConflict
		}
		return protect()
	case !errors.Is(err, ErrOwnershipMissing):
		return err
	}
	if err := protect(); err != nil {
		return err
	}
	// A replaced or expired heartbeat must not authorize the old boot after
	// the local configuration has been protected.
	heartbeat, _ := json.Marshal(boot)
	created, err := s.write(ctx, Ownership{Claim: claim}, 0,
		clientv3.Compare(clientv3.LeaseValue(key), "=", int64(lease)),
		clientv3.Compare(clientv3.Value(key), "=", string(heartbeat)))
	if err != nil || created {
		return err
	}
	current, err = s.Observe(ctx, claim.VM)
	if errors.Is(err, ErrOwnershipMissing) {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	if err != nil {
		return err
	}
	if !initialOwnerMatches(current, claim) {
		return ErrOwnershipConflict
	}
	return nil
}

func initialOwnerMatches(current Ownership, claim Claim) bool {
	return current.Claim == claim && current.Pending == nil && current.Fenced == nil
}
