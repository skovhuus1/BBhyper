//go:build linux

package cluster

import (
	"context"
	"os"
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
	if os.Geteuid() != 0 || !vm.valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	config, err := readHostOwnership(hostQuorumObserverDir, vm.ClusterID)
	if err != nil {
		return HAProtection{}, err
	}
	client, err := openAuthorizedQuorum(ctx, config, false)
	if err != nil {
		return HAProtection{}, err
	}
	defer client.Close()
	policy, _, err := newOwnershipStore(client.KV, config.ClusterID).readHAProtection(ctx, vm, haProtectionKey(vm))
	return policy, err
}

func ListHostHAProtection(ctx context.Context, clusterID string) ([]HAProtection, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(clusterID) {
		return nil, ErrHAProtectionInvalid
	}
	config, err := readHostOwnership(hostQuorumObserverDir, clusterID)
	if err != nil {
		return nil, err
	}
	client, err := openAuthorizedQuorum(ctx, config, false)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return newOwnershipStore(client.KV, config.ClusterID).listHAProtection(ctx, clusterID)
}
