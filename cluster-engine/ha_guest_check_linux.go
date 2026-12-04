//go:build linux

package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func CheckHostHAGuestCheckAccess(ctx context.Context, directory, clusterID, nodeID string) error {
	if !uuidPattern.MatchString(clusterID) || !uuidPattern.MatchString(nodeID) {
		return ErrHAProtectionInvalid
	}
	config, err := readHostOwnership(directory, clusterID)
	if err != nil {
		return err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return err
	}
	defer closeStore()
	return store.checkGuestQueueAccess(ctx, clusterID, nodeID)
}

func (s *OwnershipStore) checkGuestQueueAccess(ctx context.Context, clusterID, nodeID string) error {
	key := haGuestCheckPrefix + clusterID + "/" + nodeID + "/.permission-check"
	// etcd authorizes all requests in a transaction. No key can have a
	// negative version, so this verifies access without writing a record.
	result, err := s.kv.Txn(ctx).If(clientv3.Compare(clientv3.Version(key), "=", -1)).
		Then(clientv3.OpPut(key, "")).Commit()
	if err != nil {
		return fmt.Errorf("authorize HA guest checks for this destination: %w", err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Succeeded {
		return ErrConsensusIdentity
	}
	return nil
}

func ReconcileLocalHAGuestChecks(ctx context.Context, node NodeBoot, after int64, probe HAGuestProbe) (int64, error) {
	if _, err := os.Lstat(hostQuorumObserverDir); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	store, client, clusterID, err := openHAObserver(ctx, "")
	if err != nil {
		return after, err
	}
	defer client.Close()
	return store.reconcileGuestChecks(ctx, clusterID, node, after, probe)
}
