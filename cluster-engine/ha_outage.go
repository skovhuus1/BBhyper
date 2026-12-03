package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type HAOutageSnapshot struct {
	QuorumRevision  int64              `json:"quorumRevision"`
	Outages         []HAOutage         `json:"outages"`
	PendingHandoffs []HAPendingHandoff `json:"pendingHandoffs"`
}

type HAOutage struct {
	Protection          HAProtection `json:"protection"`
	PresentDestinations []NodeBoot   `json:"presentDestinations"`
}

type HAPendingHandoff struct {
	Handoff         Handoff   `json:"handoff"`
	SourcePresent   bool      `json:"sourcePresent"`
	DestinationBoot *NodeBoot `json:"destinationBoot,omitempty"`
}

// Read policy, ownership and leases at one quorum revision. The observations
// describe candidates and reservations. They do not authorize a disk writer.
func (s *OwnershipStore) observeHAOutages(ctx context.Context, clusterID string) (HAOutageSnapshot, error) {
	policies, revision, err := s.readHAProtectionSnapshot(ctx, clusterID)
	if err != nil {
		return HAOutageSnapshot{}, err
	}
	snapshot := HAOutageSnapshot{QuorumRevision: revision, Outages: make([]HAOutage, 0), PendingHandoffs: make([]HAPendingHandoff, 0)}
	for _, policy := range policies {
		outage, pending, err := s.observeHAOutage(ctx, policy, revision)
		if err != nil {
			return HAOutageSnapshot{}, err
		}
		if outage != nil {
			snapshot.Outages = append(snapshot.Outages, *outage)
		}
		if pending != nil {
			snapshot.PendingHandoffs = append(snapshot.PendingHandoffs, *pending)
		}
	}
	return snapshot, nil
}

func (s *OwnershipStore) observeHAOutage(ctx context.Context, policy HAProtection, revision int64) (*HAOutage, *HAPendingHandoff, error) {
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
		return nil, nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision < revision ||
		!result.Succeeded || len(result.Responses) != len(operations) {
		return nil, nil, ErrConsensusIdentity
	}
	ownership := result.Responses[0].GetResponseRange()
	if ownership == nil {
		return nil, nil, ErrConsensusIdentity
	}
	current, _, err := decodeOwnership(vm, ownership.Kvs)
	if errors.Is(err, ErrOwnershipMissing) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if current.Claim != plan.Source {
		return nil, nil, nil
	}

	var pending *HAPendingHandoff
	if current.Pending != nil {
		if current.Pending.HAApproval != policy.OperationID || !slices.Contains(plan.Destinations, current.Pending.Destination.NodeID) {
			return nil, nil, nil
		}
		pending = &HAPendingHandoff{Handoff: *current.Pending}
	}
	outage := HAOutage{Protection: policy, PresentDestinations: make([]NodeBoot, 0, len(plan.Destinations))}
	for index, id := range hosts {
		presence := result.Responses[index+1].GetResponseRange()
		if presence == nil {
			return nil, nil, ErrConsensusIdentity
		}
		boot, lease, err := decodeHostPresence(presence.Kvs, hostPresenceKey(vm.ClusterID, id), id)
		if err != nil {
			return nil, nil, err
		}
		if lease == clientv3.NoLease {
			continue
		}
		if id == source {
			if pending == nil {
				return nil, nil, nil
			}
			pending.SourcePresent = true
		} else if pending == nil {
			outage.PresentDestinations = append(outage.PresentDestinations, boot)
		} else if id == pending.Handoff.Destination.NodeID {
			pending.DestinationBoot = &boot
		}
	}
	if pending != nil {
		return nil, pending, nil
	}
	return &outage, nil, nil
}
