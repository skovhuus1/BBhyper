package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type HAOutageSnapshot struct {
	QuorumRevision int64      `json:"quorumRevision"`
	Outages        []HAOutage `json:"outages"`
}

type HAOutage struct {
	Protection          HAProtection `json:"protection"`
	PresentDestinations []NodeBoot   `json:"presentDestinations"`
}

// Use a single linearizable snapshot for policy, ownership and leases. An
// outage describes a missing heartbeat, and cannot authorize a disk writer.
func (s *OwnershipStore) observeHAOutages(ctx context.Context, clusterID string) (HAOutageSnapshot, error) {
	policies, revision, err := s.readHAProtectionSnapshot(ctx, clusterID)
	if err != nil {
		return HAOutageSnapshot{}, err
	}
	snapshot := HAOutageSnapshot{QuorumRevision: revision, Outages: make([]HAOutage, 0)}
	for _, policy := range policies {
		outage, err := s.observeHAOutage(ctx, policy, revision)
		if err != nil {
			return HAOutageSnapshot{}, err
		}
		if outage != nil {
			snapshot.Outages = append(snapshot.Outages, *outage)
		}
	}
	return snapshot, nil
}

func (s *OwnershipStore) observeHAOutage(ctx context.Context, policy HAProtection, revision int64) (*HAOutage, error) {
	vm, plan := policy.VM, policy.Plan
	source := plan.Source.Owner.NodeID
	hosts := make([]string, 0, len(plan.Destinations)+1)
	hosts = append(hosts, source)
	hosts = append(hosts, plan.Destinations...)
	atSnapshot := clientv3.WithRev(revision)
	operations := make([]clientv3.Op, 0, len(hosts)+1)
	operations = append(operations, clientv3.OpGet(vm.key(), atSnapshot))
	for _, id := range hosts {
		operations = append(operations, clientv3.OpGet(hostPresenceKey(vm.ClusterID, id), atSnapshot))
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := s.kv.Txn(probe).Then(operations...).Commit()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision < revision ||
		!result.Succeeded || len(result.Responses) != len(operations) {
		return nil, ErrConsensusIdentity
	}
	ownership := result.Responses[0].GetResponseRange()
	if ownership == nil {
		return nil, ErrConsensusIdentity
	}
	current, _, err := decodeOwnership(vm, ownership.Kvs)
	if errors.Is(err, ErrOwnershipMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if current.Claim != plan.Source || current.Pending != nil {
		return nil, nil
	}
	outage := HAOutage{Protection: policy, PresentDestinations: make([]NodeBoot, 0, len(plan.Destinations))}
	for index, id := range hosts {
		presence := result.Responses[index+1].GetResponseRange()
		if presence == nil {
			return nil, ErrConsensusIdentity
		}
		boot, lease, err := decodeHostPresence(presence.Kvs, hostPresenceKey(vm.ClusterID, id), id)
		if err != nil {
			return nil, err
		}
		if lease == clientv3.NoLease {
			continue
		}
		if id == source {
			// A newly booted source also prevents automatic consideration.
			return nil, nil
		}
		outage.PresentDestinations = append(outage.PresentDestinations, boot)
	}
	return &outage, nil
}
