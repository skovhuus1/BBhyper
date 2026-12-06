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
	QuorumRevision     int64                 `json:"quorumRevision"`
	Outages            []HAOutage            `json:"outages"`
	PendingHandoffs    []HAPendingHandoff    `json:"pendingHandoffs"`
	PendingActivations []HAPendingActivation `json:"pendingActivations"`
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

type HAPendingActivation struct {
	Handoff            Handoff `json:"handoff"`
	DefinitionRevision string  `json:"definitionRevision"`
	DestinationPresent bool    `json:"destinationPresent"`
}

// Read policy, ownership and leases at one quorum revision. The observations
// describe candidates and reservations. They do not authorize a disk writer.
func (s *OwnershipStore) observeHAOutages(ctx context.Context, clusterID string) (HAOutageSnapshot, error) {
	return s.observeHADestination(ctx, clusterID, "")
}

func (s *OwnershipStore) observeHADestination(ctx context.Context, clusterID, destinationID string) (HAOutageSnapshot, error) {
	policies, revision, err := s.readHAProtectionSnapshot(ctx, clusterID)
	if err != nil {
		return HAOutageSnapshot{}, err
	}
	snapshot := HAOutageSnapshot{
		QuorumRevision: revision, Outages: make([]HAOutage, 0),
		PendingHandoffs: make([]HAPendingHandoff, 0), PendingActivations: make([]HAPendingActivation, 0),
	}
	for _, policy := range policies {
		if destinationID != "" && !slices.Contains(policy.Plan.Destinations, destinationID) {
			continue
		}
		if err := s.collectHAState(ctx, policy, &snapshot); err != nil {
			return HAOutageSnapshot{}, err
		}
	}
	return snapshot, nil
}

func (s *OwnershipStore) collectHAState(ctx context.Context, policy HAProtection, snapshot *HAOutageSnapshot) error {
	revision := snapshot.QuorumRevision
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
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision < revision ||
		!result.Succeeded || len(result.Responses) != len(operations) {
		return ErrConsensusIdentity
	}
	ownership := result.Responses[0].GetResponseRange()
	if ownership == nil {
		return ErrConsensusIdentity
	}
	current, _, err := decodeOwnership(vm, ownership.Kvs)
	if errors.Is(err, ErrOwnershipMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	policy = policy.forOwnership(current)
	plan = policy.Plan
	if current.Claim != plan.Source {
		if current.Pending != nil || current.Fenced == nil || current.HAStartConfirmed {
			return nil
		}
		move := current.Fenced.Handoff
		destination := move.Destination.NodeID
		index := slices.Index(hosts, destination)
		if move.HAApproval != policy.OperationID || move.Previous != plan.Source || index < 1 {
			return nil
		}
		presence := result.Responses[index+1].GetResponseRange()
		if presence == nil {
			return ErrConsensusIdentity
		}
		boot, lease, err := decodeHostPresence(presence.Kvs, hostPresenceKey(vm.ClusterID, destination), destination)
		if err != nil {
			return err
		}
		snapshot.PendingActivations = append(snapshot.PendingActivations, HAPendingActivation{
			Handoff: move, DefinitionRevision: plan.DefinitionRevision,
			DestinationPresent: lease != clientv3.NoLease && boot == move.Destination,
		})
		return nil
	}

	var pending *HAPendingHandoff
	if current.Pending != nil {
		if current.Pending.HAApproval != policy.OperationID || !slices.Contains(plan.Destinations, current.Pending.Destination.NodeID) {
			return nil
		}
		pending = &HAPendingHandoff{Handoff: *current.Pending}
	}
	outage := HAOutage{Protection: policy, PresentDestinations: make([]NodeBoot, 0, len(plan.Destinations))}
	for index, id := range hosts {
		presence := result.Responses[index+1].GetResponseRange()
		if presence == nil {
			return ErrConsensusIdentity
		}
		boot, lease, err := decodeHostPresence(presence.Kvs, hostPresenceKey(vm.ClusterID, id), id)
		if err != nil {
			return err
		}
		if lease == clientv3.NoLease {
			continue
		}
		if id == source {
			if pending == nil {
				return nil
			}
			pending.SourcePresent = true
		} else if pending == nil {
			outage.PresentDestinations = append(outage.PresentDestinations, boot)
		} else if id == pending.Handoff.Destination.NodeID {
			pending.DestinationBoot = &boot
		}
	}
	if pending != nil {
		if pending.SourcePresent {
			snapshot.PendingHandoffs = append(snapshot.PendingHandoffs, *pending)
			return nil
		}
	}
	waiting, err := s.hasHostRestartGuard(ctx, vm.ClusterID, plan.Source.Owner, revision)
	if err != nil || waiting {
		return err
	}
	if pending == nil {
		snapshot.Outages = append(snapshot.Outages, outage)
	} else {
		snapshot.PendingHandoffs = append(snapshot.PendingHandoffs, *pending)
	}
	return nil
}
