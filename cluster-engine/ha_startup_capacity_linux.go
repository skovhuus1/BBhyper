//go:build linux

package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

type HAStartupPolicy struct {
	Budget    HAHostBudget
	Protected map[Claim]HAResources
}

// ReadHostHAStartupPolicy returns the host's limits and its protected claims
// from one quorum revision.
func ReadHostHAStartupPolicy(ctx context.Context, node NodeBoot) (HAStartupPolicy, error) {
	if os.Geteuid() != 0 || !node.valid() {
		return HAStartupPolicy{}, ErrHAAdmissionInvalid
	}
	clusterID, config, err := loadHostOwnership(hostQuorumObserverDir, "")
	if err != nil {
		return HAStartupPolicy{}, err
	}
	client, err := newQuorumClient(config)
	if err != nil {
		return HAStartupPolicy{}, err
	}
	defer client.Close()
	store := newOwnershipStore(client.KV, config.ClusterID)
	snapshot, err := store.readHAAdmissionRecord(ctx, clusterID, haTakeoverAdmissionKey(clusterID))
	if errors.Is(err, rpctypes.ErrPermissionDenied) {
		// Ownership-only credentials predate HA. Enabled heartbeat hosts must
		// be able to read their HA policy. Errors reading an active policy's
		// workloads below never fall back to ordinary startup.
		if _, active := os.Lstat("/etc/systemd/system/multi-user.target.wants/" + hostHeartbeatUnit); os.IsNotExist(active) {
			return HAStartupPolicy{}, nil
		}
	}
	if err != nil {
		return HAStartupPolicy{}, err
	}
	if snapshot.admission.Plan == nil {
		return HAStartupPolicy{}, nil
	}
	for _, host := range snapshot.admission.Plan.Hosts {
		if host.NodeID != node.NodeID || host.GuestLimit == (HAResources{}) {
			continue
		}
		reader, err := openAuthorizedQuorum(ctx, config, false)
		if err != nil {
			return HAStartupPolicy{}, err
		}
		defer reader.Close()
		return newOwnershipStore(reader.KV, config.ClusterID).readHAStartupPolicy(ctx, snapshot, node, host)
	}
	return HAStartupPolicy{}, nil
}

func (s *OwnershipStore) readHAStartupPolicy(ctx context.Context, snapshot haAdmissionSnapshot, node NodeBoot, budget HAHostBudget) (HAStartupPolicy, error) {
	result := HAStartupPolicy{Budget: budget, Protected: make(map[Claim]HAResources)}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	policies, _, err := s.readHAProtectionsAt(probe, snapshot.admission.ClusterID, snapshot.quorumRevision)
	if err != nil {
		return HAStartupPolicy{}, err
	}
	for _, policy := range policies {
		entry, err := s.kv.Get(probe, policy.VM.key(), clientv3.WithRev(snapshot.quorumRevision))
		if err != nil {
			return HAStartupPolicy{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if entry.Header == nil || entry.Header.ClusterId != s.clusterID {
			return HAStartupPolicy{}, ErrConsensusIdentity
		}
		ownership, _, err := decodeOwnership(policy.VM, entry.Kvs)
		if err != nil {
			return HAStartupPolicy{}, err
		}
		if ownership.Claim.Owner != node {
			continue
		}
		policy = policy.forOwnership(ownership)
		proof := ownership.Fenced
		if ownership.Claim == policy.Plan.Source || (proof != nil && proof.Handoff.HAApproval == policy.OperationID && proof.Handoff.Previous == policy.Plan.Source) {
			if !policy.Plan.Resources.valid() {
				return HAStartupPolicy{}, ErrHAAdmissionInvalid
			}
			result.Protected[ownership.Claim] = policy.Plan.Resources
		}
	}
	return result, nil
}
