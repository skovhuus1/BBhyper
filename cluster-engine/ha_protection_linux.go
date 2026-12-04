//go:build linux

package cluster

import (
	"context"
	"os"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func ChangeHostHAProtection(ctx context.Context, nodeID string, request HAProtectionChange) (HAProtection, error) {
	if !request.Valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	store, client, err := openHAAdministrator(ctx, nodeID, request.VM.ClusterID)
	if err != nil {
		return HAProtection{}, err
	}
	defer client.Close()
	return store.changeHAProtection(ctx, request)
}

func openHAAdministrator(ctx context.Context, nodeID, clusterID string) (*OwnershipStore, *clientv3.Client, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(nodeID) || !uuidPattern.MatchString(clusterID) {
		return nil, nil, ErrHAProtectionInvalid
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, nodeID, clusterID)
	if err != nil {
		return nil, nil, err
	}
	client, err := openAuthorizedQuorum(ctx, config, true)
	if err != nil {
		return nil, nil, err
	}
	return newOwnershipStore(client.KV, config.ClusterID), client, nil
}

func ReadHostHAProtection(ctx context.Context, vm VM) (HAProtection, error) {
	if !vm.valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	store, client, _, err := openHAObserver(ctx, vm.ClusterID)
	if err != nil {
		return HAProtection{}, err
	}
	defer client.Close()
	policy, _, err := store.readHAProtection(ctx, vm, haProtectionKey(vm))
	return policy, err
}

func ListHostHAProtection(ctx context.Context, clusterID string) ([]HAProtection, error) {
	store, client, _, err := openHAObserver(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return store.listHAProtection(ctx, clusterID)
}

func ObserveHostHAOutages(ctx context.Context, clusterID string) (HAOutageSnapshot, error) {
	if !uuidPattern.MatchString(clusterID) {
		return HAOutageSnapshot{}, ErrHAProtectionInvalid
	}
	return observeHostHAOutages(ctx, clusterID, "")
}

func ObserveLocalHAOutages(ctx context.Context, nodeID string) (HAOutageSnapshot, error) {
	if !uuidPattern.MatchString(nodeID) {
		return HAOutageSnapshot{}, ErrHAProtectionInvalid
	}
	return observeHostHAOutages(ctx, "", nodeID)
}

func observeHostHAOutages(ctx context.Context, clusterID, destinationID string) (HAOutageSnapshot, error) {
	store, client, actualCluster, err := openHAObserver(ctx, clusterID)
	if err != nil {
		return HAOutageSnapshot{}, err
	}
	defer client.Close()
	return store.observeHADestination(ctx, actualCluster, destinationID)
}

func openHAObserver(ctx context.Context, clusterID string) (*OwnershipStore, *clientv3.Client, string, error) {
	if os.Geteuid() != 0 || (clusterID != "" && !uuidPattern.MatchString(clusterID)) {
		return nil, nil, "", ErrHAProtectionInvalid
	}
	actualCluster, config, err := loadHostOwnership(hostQuorumObserverDir, clusterID)
	if err != nil {
		return nil, nil, "", err
	}
	client, err := openAuthorizedQuorum(ctx, config, false)
	if err != nil {
		return nil, nil, "", err
	}
	return newOwnershipStore(client.KV, config.ClusterID), client, actualCluster, nil
}
