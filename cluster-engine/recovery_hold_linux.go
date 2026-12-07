//go:build linux

package cluster

import (
	"context"
	"os"

	"go.uber.org/zap"
)

// HoldHostQuorumRecovery imports inert evidence using a new enrolled
// administrator. The archived cluster's credentials are never installed.
func HoldHostQuorumRecovery(ctx context.Context, node, source, digest string, target uint64, state ArchivedQuorumState) (QuorumRecoveryHold, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(node) || target == 0 || target == state.EtcdCluster {
		return QuorumRecoveryHold{}, ErrQuorumRecoveryTarget
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, node, state.ClusterID)
	if err != nil {
		return QuorumRecoveryHold{}, err
	}
	if config.ClusterID != target {
		return QuorumRecoveryHold{}, ErrConsensusIdentity
	}
	return holdQuorumRecovery(ctx, config, source, digest, state)
}

func holdQuorumRecovery(ctx context.Context, config OwnershipConnection, source, digest string, state ArchivedQuorumState) (QuorumRecoveryHold, error) {
	if config.ClusterID == state.EtcdCluster {
		return QuorumRecoveryHold{}, ErrQuorumRecoveryTarget
	}
	config.logger = zap.NewNop()
	for _, endpoint := range config.Endpoints {
		candidate := config
		candidate.Endpoints = []string{endpoint}
		access := confirmQuorumEndpoint(ctx, candidate)
		if access.state == QuorumAuthorizationDisabled || access.state == QuorumConfirmed && !access.admin {
			return QuorumRecoveryHold{}, ErrMembershipAuthorization
		}
		if access.state != QuorumConfirmed {
			continue
		}
		client, err := newQuorumClient(candidate)
		if err != nil {
			return QuorumRecoveryHold{}, err
		}
		defer client.Close()
		store := newOwnershipStore(client.KV, candidate.ClusterID)
		return store.importQuorumRecovery(ctx, QuorumRecoveryHold{
			Version: 1, ClusterID: state.ClusterID, ArchiveSHA256: digest, SourceNode: source,
			SourceEtcd: state.EtcdCluster, TargetEtcd: candidate.ClusterID, Claims: len(state.Claims),
		}, state.Claims)
	}
	return QuorumRecoveryHold{}, ErrConsensusUnavailable
}
