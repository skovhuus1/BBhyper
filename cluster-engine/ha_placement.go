package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const (
	haReadinessPrefix = "/bbhyper/v1/ha-readiness/"
	haReadinessTTL    = 30
)

var (
	ErrHAReadinessUnconfirmed = errors.New("quorum could not confirm HA destination readiness")
	ErrHAPlacementChanged     = errors.New("this boot is not the selected HA destination")
)

type HAReadiness struct {
	VM                 VM       `json:"vm"`
	Destination        NodeBoot `json:"destination"`
	ApprovalID         string   `json:"approvalId"`
	DefinitionRevision string   `json:"definitionRevision"`
	GuestUplinkSlots   uint16   `json:"guestUplinkSlots,omitempty"`
}

type HAPlacement struct {
	VM          VM        `json:"vm"`
	ApprovalID  string    `json:"approvalId"`
	Destination *NodeBoot `json:"destination,omitempty"`
}

func (ready HAReadiness) key() string {
	return haReadinessPrefix + ready.VM.ClusterID + "/" + ready.Destination.NodeID + "/" + ready.VM.ID
}

func (ready HAReadiness) matches(policy HAProtection) bool {
	plan := policy.Plan
	return ready.VM.valid() && ready.Destination.valid() && plan != nil &&
		ready.VM == policy.VM && ready.ApprovalID == policy.OperationID &&
		ready.DefinitionRevision == plan.DefinitionRevision && ready.GuestUplinkSlots == plan.GuestUplinkSlots &&
		slices.Contains(plan.Destinations, ready.Destination.NodeID)
}

// recordHAReadiness binds the report to the current source, policy and the
// destination heartbeat. The separate lease expires even if the host remains up.
func (s *OwnershipStore) recordHAReadiness(ctx context.Context, ready HAReadiness, lease clientv3.LeaseID) error {
	vm := ready.VM
	if lease == clientv3.NoLease || !vm.valid() || !ready.Destination.valid() {
		return ErrHAReadinessUnconfirmed
	}
	policyKey := haProtectionKey(vm)
	policy, approvalRevision, err := s.readHAProtection(ctx, vm, policyKey)
	if err != nil {
		return err
	}
	current, ownershipRevision, err := s.read(ctx, vm)
	if err != nil {
		return err
	}
	policy = policy.forOwnership(current)
	if !ready.matches(policy) {
		return ErrHAProtectionConflict
	}
	if current.Claim != policy.Plan.Source {
		return ErrOwnershipConflict
	}
	checks := []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(policyKey), "=", approvalRevision),
		clientv3.Compare(clientv3.ModRevision(vm.key()), "=", ownershipRevision),
	}
	if pending := current.Pending; pending != nil && pending.Destination.NodeID != ready.Destination.NodeID {
		if !pending.HAAutomatic || !policy.Plan.Automatic || pending.HAApproval != ready.ApprovalID {
			return ErrOwnershipConflict
		}
		checks = append(checks, clientv3.Compare(clientv3.Version(hostPresenceKey(vm.ClusterID, pending.Destination.NodeID)), "=", 0))
	}
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	presenceKey := hostPresenceKey(vm.ClusterID, ready.Destination.NodeID)
	boot, active, err := readHostPresence(probe, s.kv, s.clusterID, presenceKey, ready.Destination.NodeID)
	if err != nil {
		return err
	}
	if boot != ready.Destination || active == clientv3.NoLease {
		return ErrHADestinationUnconfirmed
	}
	presence, err := json.Marshal(boot)
	if err != nil {
		return err
	}
	body, err := json.Marshal(ready)
	if err != nil {
		return err
	}
	checks = append(checks, clientv3.Compare(clientv3.LeaseValue(presenceKey), "=", int64(active)),
		clientv3.Compare(clientv3.Value(presenceKey), "=", string(presence)))
	result, err := s.kv.Txn(probe).If(checks...).Then(clientv3.OpPut(ready.key(), string(body), clientv3.WithLease(lease))).Commit()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return ErrConsensusIdentity
	}
	if !result.Succeeded {
		return ErrHAReadinessUnconfirmed
	}
	return nil
}

// chooseHAPlacement reads ownership, source heartbeat and candidate leases at
// one revision. The selected candidate and every higher-priority candidate
// must remain unchanged if a caller uses the selection to reserve ownership.
func (s *OwnershipStore) chooseHAPlacement(ctx context.Context, vm VM, automatic bool) (HAPlacement, []clientv3.Cmp, error) {
	if !vm.valid() {
		return HAPlacement{}, nil, ErrHAProtectionInvalid
	}
	policyKey := haProtectionKey(vm)
	policy, policyRevision, err := s.readHAProtection(ctx, vm, policyKey)
	if err != nil {
		return HAPlacement{}, nil, err
	}
	plan := policy.Plan
	if plan == nil || (automatic && !plan.Automatic) {
		return HAPlacement{}, nil, ErrHAProtectionConflict
	}
	placement := HAPlacement{VM: vm, ApprovalID: policy.OperationID}
	source := plan.Source.Owner.NodeID
	sourceKey := hostPresenceKey(vm.ClusterID, source)
	approval := clientv3.Compare(clientv3.ModRevision(policyKey), "=", policyRevision)
	operations := []clientv3.Op{clientv3.OpGet(vm.key()), clientv3.OpGet(sourceKey)}
	for _, destination := range plan.Destinations {
		report := HAReadiness{VM: vm, Destination: NodeBoot{NodeID: destination}}
		operations = append(operations, clientv3.OpGet(hostPresenceKey(vm.ClusterID, destination)),
			clientv3.OpGet(report.key()), clientv3.OpGet(hostPlacementKey(vm.ClusterID, destination)))
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	state, err := s.kv.Txn(probe).If(approval).Then(operations...).Commit()
	if err != nil {
		return HAPlacement{}, nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if state.Header == nil || state.Header.ClusterId != s.clusterID {
		return HAPlacement{}, nil, ErrConsensusIdentity
	}
	if !state.Succeeded {
		return HAPlacement{}, nil, ErrHAProtectionConflict
	}
	records := make([][]*mvccpb.KeyValue, len(operations))
	if len(state.Responses) != len(records) {
		return HAPlacement{}, nil, ErrConsensusIdentity
	}
	for i, response := range state.Responses {
		result := response.GetResponseRange()
		if result == nil || len(result.Kvs) > 1 {
			return HAPlacement{}, nil, ErrConsensusIdentity
		}
		records[i] = result.Kvs
	}
	current, ownerRevision, err := decodeOwnership(vm, records[0])
	if errors.Is(err, ErrOwnershipMissing) {
		return placement, nil, nil
	}
	if err != nil {
		return HAPlacement{}, nil, err
	}
	policy = policy.forOwnership(current)
	plan = policy.Plan
	if current.Claim != plan.Source || len(records[1]) != 0 {
		return placement, nil, nil
	}
	waiting, err := s.hasHostRestartGuard(ctx, vm.ClusterID, plan.Source.Owner, state.Header.Revision)
	if err != nil || waiting {
		return placement, nil, err
	}
	checks := []clientv3.Cmp{approval, clientv3.Compare(clientv3.ModRevision(vm.key()), "=", ownerRevision),
		clientv3.Compare(clientv3.Version(sourceKey), "=", 0), noHostRestartGuard(vm.ClusterID, plan.Source.Owner),
		clientv3.Compare(clientv3.ModRevision(hostPlacementPrefix(vm.ClusterID)), "<", state.Header.Revision+1).WithPrefix()}
	if pending := current.Pending; pending != nil {
		holder := pending.Destination.NodeID
		index := slices.Index(plan.Destinations, holder)
		if !automatic || !pending.HAAutomatic || pending.HAApproval != policy.OperationID || index < 0 || len(records[2+index*3]) != 0 {
			return placement, nil, nil
		}
		checks = append(checks, clientv3.Compare(clientv3.Version(hostPresenceKey(vm.ClusterID, holder)), "=", 0))
	}
	capacity, capacityChecks, err := s.readHATakeoverCapacity(ctx, vm)
	if err != nil {
		return HAPlacement{}, nil, err
	}
	checks = append(checks, capacityChecks...)
	for i, id := range plan.Destinations {
		presence, reports, placementRecords := records[2+i*3], records[3+i*3], records[4+i*3]
		presenceKey := hostPresenceKey(vm.ClusterID, id)
		placementKey := hostPlacementKey(vm.ClusterID, id)
		hostPlacement, err := decodeHostPlacement(placementKey, placementRecords)
		if err != nil {
			return HAPlacement{}, nil, err
		}
		ready := HAReadiness{VM: vm, Destination: NodeBoot{NodeID: id},
			ApprovalID: policy.OperationID, DefinitionRevision: plan.DefinitionRevision, GuestUplinkSlots: plan.GuestUplinkSlots}
		readyKey := ready.key()
		boot, lease, err := decodeHostPresence(presence, presenceKey, id)
		if err != nil {
			return HAPlacement{}, nil, err
		}
		checks = append(checks,
			clientv3.Compare(clientv3.ModRevision(presenceKey), "=", recordRevision(presence)),
			clientv3.Compare(clientv3.ModRevision(readyKey), "=", recordRevision(reports)))
		ready.Destination = boot
		if !hostPlacement.Paused && lease != clientv3.NoLease && matchesReadiness(reports, ready) {
			fits, err := capacity.fits(ctx, policy.OperationID, id)
			if err != nil {
				return HAPlacement{}, nil, err
			}
			if fits {
				placement.Destination = &boot
				return placement, checks, nil
			}
		}
	}
	return placement, nil, nil
}

func (s *OwnershipStore) compareFreshHAReadiness(ctx context.Context, move Handoff) ([]clientv3.Cmp, error) {
	vm := move.Previous.VM
	key := haProtectionKey(vm)
	policy, revision, err := s.readEffectiveHAProtection(ctx, vm)
	if err != nil {
		return nil, err
	}
	if policy.OperationID != move.HAApproval || policy.Plan == nil || policy.Plan.Source != move.Previous {
		return nil, ErrHAProtectionConflict
	}
	ready := HAReadiness{VM: vm, Destination: move.Destination, ApprovalID: policy.OperationID,
		DefinitionRevision: policy.Plan.DefinitionRevision, GuestUplinkSlots: policy.Plan.GuestUplinkSlots}
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	entry, err := s.kv.Get(probe, ready.key())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if entry.Header == nil || entry.Header.ClusterId != s.clusterID {
		return nil, ErrConsensusIdentity
	}
	if !matchesReadiness(entry.Kvs, ready) {
		return nil, ErrHAReadinessUnconfirmed
	}
	return []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(key), "=", revision),
		clientv3.Compare(clientv3.ModRevision(ready.key()), "=", entry.Kvs[0].ModRevision),
	}, nil
}

func recordRevision(records []*mvccpb.KeyValue) int64 {
	if len(records) == 1 && records[0] != nil {
		return records[0].ModRevision
	}
	return 0
}

func matchesReadiness(records []*mvccpb.KeyValue, want HAReadiness) bool {
	if len(records) != 1 || records[0] == nil || string(records[0].Key) != want.key() ||
		records[0].Lease == 0 || records[0].ModRevision <= 0 || len(records[0].Value) > 2048 {
		return false
	}
	var ready HAReadiness
	return json.Unmarshal(records[0].Value, &ready) == nil && ready == want
}
