//go:build linux

package cluster

import (
	"context"
	"os"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func ChangeHostHAProtection(ctx context.Context, nodeID string, request HAProtectionChange) (HAProtection, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(nodeID) || !request.Valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, nodeID, request.VM.ClusterID)
	if err != nil {
		return HAProtection{}, err
	}
	client, err := openAuthorizedQuorum(ctx, config, true)
	if err != nil {
		return HAProtection{}, err
	}
	defer client.Close()
	return newOwnershipStore(client.KV, config.ClusterID).changeHAProtection(ctx, request)
}

func ReadHostHAProtection(ctx context.Context, vm VM) (HAProtection, error) {
	if !vm.valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	store, client, err := openHAObserver(ctx, vm.ClusterID)
	if err != nil {
		return HAProtection{}, err
	}
	defer client.Close()
	policy, _, err := store.readHAProtection(ctx, vm, haProtectionKey(vm))
	return policy, err
}

func ListHostHAProtection(ctx context.Context, clusterID string) ([]HAProtection, error) {
	store, client, err := openHAObserver(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return store.listHAProtection(ctx, clusterID)
}

func ObserveHostHAOutages(ctx context.Context, clusterID string) (HAOutageSnapshot, error) {
	store, client, err := openHAObserver(ctx, clusterID)
	if err != nil {
		return HAOutageSnapshot{}, err
	}
	defer client.Close()
	return store.observeHAOutages(ctx, clusterID)
}

func openHAObserver(ctx context.Context, clusterID string) (*OwnershipStore, *clientv3.Client, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(clusterID) {
		return nil, nil, ErrHAProtectionInvalid
	}
	config, err := readHostOwnership(hostQuorumObserverDir, clusterID)
	if err != nil {
		return nil, nil, err
	}
	client, err := openAuthorizedQuorum(ctx, config, false)
	if err != nil {
		return nil, nil, err
	}
	return newOwnershipStore(client.KV, config.ClusterID), client, nil
}
