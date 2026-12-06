package cluster

import (
	"context"
	"fmt"
	"slices"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type haTakeoverHost struct {
	index   int
	present bool
}

type haTakeoverCapacity struct {
	hosts     map[string]haTakeoverHost
	remaining []HAResources
	displaced []haCapacityWorkload
	requested HAProtection
}

// The allocation itself lives in Ownership.Pending or the committed claim.
// All reservations compare the same ownership range so simultaneous writers
// cannot both commit from the same unallocated capacity.
func (s *OwnershipStore) readHATakeoverCapacity(ctx context.Context, vm VM) (*haTakeoverCapacity, []clientv3.Cmp, error) {
	key := haTakeoverAdmissionKey(vm.ClusterID)
	snapshot, err := s.readHAAdmissionRecord(ctx, vm.ClusterID, key)
	if err != nil {
		return nil, nil, err
	}
	checks := []clientv3.Cmp{clientv3.Compare(clientv3.ModRevision(key), "=", snapshot.revision)}
	plan := snapshot.admission.Plan
	if plan == nil {
		return nil, checks, nil
	}
	revision := snapshot.quorumRevision
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	policies, _, err := s.readHAProtectionsAt(probe, vm.ClusterID, revision)
	if err != nil {
		return nil, nil, err
	}
	capacity := &haTakeoverCapacity{
		hosts: make(map[string]haTakeoverHost, len(plan.Hosts)), remaining: make([]HAResources, len(plan.Hosts)),
	}
	checks = append(checks, clientv3.Compare(clientv3.ModRevision(ownershipPrefix+vm.ClusterID+"/"), "<", revision+1).WithPrefix())
	for i, host := range plan.Hosts {
		key := hostPresenceKey(vm.ClusterID, host.NodeID)
		entry, err := s.kv.Get(probe, key, clientv3.WithRev(revision))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if entry.Header == nil || entry.Header.ClusterId != s.clusterID {
			return nil, nil, ErrConsensusIdentity
		}
		_, lease, err := decodeHostPresence(entry.Kvs, key, host.NodeID)
		if err != nil {
			return nil, nil, err
		}
		present := lease != clientv3.NoLease
		capacity.hosts[host.NodeID] = haTakeoverHost{index: i, present: present}
		if present {
			capacity.remaining[i] = host.Available
		}
		checks = append(checks, clientv3.Compare(clientv3.ModRevision(key), "=", recordRevision(entry.Kvs)))
	}
	for _, policy := range policies {
		if !policy.Plan.Resources.valid() {
			return nil, nil, takeoverCapacityDenied(policy.VM.ID, "unmeasured_workload")
		}
		if policy.VM == vm {
			capacity.requested = policy
			continue
		}
		entry, err := s.kv.Get(probe, policy.VM.key(), clientv3.WithRev(revision))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if entry.Header == nil || entry.Header.ClusterId != s.clusterID {
			return nil, nil, ErrConsensusIdentity
		}
		ownership, _, err := decodeOwnership(policy.VM, entry.Kvs)
		if err != nil {
			return nil, nil, err
		}
		if err := capacity.account(policy, ownership); err != nil {
			return nil, nil, err
		}
	}
	if capacity.requested.Plan == nil {
		return nil, nil, ErrHAProtectionConflict
	}
	return capacity, checks, nil
}

func (capacity *haTakeoverCapacity) account(policy HAProtection, ownership Ownership) error {
	policy = policy.forOwnership(ownership)
	owner, known := capacity.hosts[ownership.Claim.Owner.NodeID]
	if !known {
		return takeoverCapacityDenied(policy.VM.ID, "unknown_owner_budget")
	}
	if pending := ownership.Pending; pending != nil {
		reserved, known := capacity.hosts[pending.Destination.NodeID]
		if !known {
			return takeoverCapacityDenied(policy.VM.ID, "unknown_destination_budget")
		}
		if reserved.present {
			if err := capacity.charge(policy, reserved); err != nil {
				return err
			}
			if !owner.present || owner == reserved {
				return nil
			}
		}
	}
	if owner.present {
		return capacity.charge(policy, owner)
	}
	// An earlier handoff moved this guest away from its approved source. Its
	// new owner alone may run it until a new policy authorizes more targets.
	if ownership.Claim != policy.Plan.Source {
		return nil
	}
	workload := haCapacityWorkload{vm: policy.VM.ID, required: policy.Plan.Resources}
	for _, id := range policy.Plan.Destinations {
		if host := capacity.hosts[id]; host.present {
			workload.destinations = append(workload.destinations, host.index)
		}
	}
	if len(workload.destinations) != 0 {
		capacity.displaced = append(capacity.displaced, workload)
	}
	return nil
}

func (capacity *haTakeoverCapacity) charge(policy HAProtection, host haTakeoverHost) error {
	remaining, fits := capacity.remaining[host.index].subtract(policy.Plan.Resources)
	if !fits {
		return takeoverCapacityDenied(policy.VM.ID, "insufficient_capacity")
	}
	capacity.remaining[host.index] = remaining
	return nil
}

func (capacity *haTakeoverCapacity) fits(ctx context.Context, approval, destination string) (bool, error) {
	if capacity == nil {
		return true, nil
	}
	if capacity.requested.OperationID != approval {
		return false, ErrHAProtectionConflict
	}
	host := capacity.hosts[destination]
	if !host.present {
		return false, nil
	}
	remaining := slices.Clone(capacity.remaining)
	available, fits := remaining[host.index].subtract(capacity.requested.Plan.Resources)
	if !fits {
		return false, nil
	}
	remaining[host.index] = available
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	fits, _, err := fitDisplacedHAWorkloads(probe, remaining, slices.Clone(capacity.displaced))
	return fits, err
}

func (s *OwnershipStore) checkHATakeoverCapacity(ctx context.Context, move Handoff) ([]clientv3.Cmp, error) {
	capacity, checks, err := s.readHATakeoverCapacity(ctx, move.Previous.VM)
	if err != nil {
		return nil, err
	}
	fits, err := capacity.fits(ctx, move.HAApproval, move.Destination.NodeID)
	if err != nil {
		return nil, err
	}
	if !fits {
		return nil, takeoverCapacityDenied(move.Previous.VM.ID, "insufficient_capacity")
	}
	return checks, nil
}

func takeoverCapacityDenied(id, reason string) *HAAdmissionError {
	return &HAAdmissionError{Report: HAAdmissionReport{VMID: id, Reason: reason}}
}
