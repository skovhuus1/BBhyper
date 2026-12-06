package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrHAHandoffBlocked         = errors.New("quorum did not confirm HA approval, source absence and destination boot")
	ErrHADestinationUnconfirmed = errors.New("quorum could not confirm the approved destination's current boot")
)

// confirmHAStart records that the destination observed its guest running. A
// subsequent retry must not start a guest that has since been shut down.
func (s *OwnershipStore) confirmHAStart(ctx context.Context, move Handoff, guest *HAGuestCheckTarget) error {
	if !move.valid() || move.HAApproval == "" {
		return ErrOwnershipConflict
	}
	current, revision, err := s.read(ctx, move.Previous.VM)
	if err != nil {
		return err
	}
	if !current.completed(move) {
		return ErrOwnershipConflict
	}
	if current.HAStartConfirmed {
		return nil
	}
	receipt := HAFailoverEvent{Handoff: move, ConfirmedAt: time.Now().UTC()}
	key := receipt.key()
	target := key
	var record any = receipt
	conditions := []clientv3.Cmp{clientv3.Compare(clientv3.Version(key), "=", 0)}
	if guest != nil {
		if guest.valid() {
			target = receipt.guestCheckKey()
			record = pendingHAGuestCheck{Event: receipt, Target: *guest}
			conditions = append(conditions, clientv3.Compare(clientv3.Version(target), "=", 0))
		} else {
			receipt.GuestCheck = &HAGuestCheck{State: HAGuestInterrupted, CheckedAt: receipt.ConfirmedAt}
			record = receipt
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	current.HAStartConfirmed = true
	confirmed, err := s.writeOwnership(ctx, current, revision, []clientv3.Op{clientv3.OpPut(target, string(data))}, conditions...)
	if err != nil || confirmed {
		return err
	}
	current, err = s.Observe(ctx, move.Previous.VM)
	if err != nil {
		return err
	}
	if !current.completed(move) || !current.HAStartConfirmed {
		return ErrOwnershipConflict
	}
	return nil
}

// A reserved HA handoff can resume on the same host's current boot while the
// source still owns the VM. The new boot must independently confirm fencing.
func (move Handoff) matchesPending(pending Handoff) bool {
	return move == pending || (move.sameHAOperation(pending) && pending.Destination.NodeID == move.Destination.NodeID)
}

func (move Handoff) sameHAOperation(pending Handoff) bool {
	return move.HAApproval != "" && pending.HAApproval == move.HAApproval &&
		pending.ID == move.ID && pending.Previous == move.Previous &&
		pending.HAPlacement == move.HAPlacement && pending.HAAutomatic == move.HAAutomatic
}

func (move Handoff) replacesAutomaticDestination(pending Handoff) bool {
	return move.HAAutomatic && move.sameHAOperation(pending) && move.Destination.NodeID != pending.Destination.NodeID
}

// A read-only outage report is informational. The transaction that starts or
// resumes an HA handoff must independently authorize policy and both hosts.
func (s *OwnershipStore) reserveHAHandoff(ctx context.Context, move Handoff) error {
	if !move.valid() || move.HAApproval == "" {
		return ErrHAProtectionInvalid
	}
	current, revision, err := s.read(ctx, move.Previous.VM)
	if err != nil {
		return err
	}
	if current.completed(move) {
		return nil
	}
	replacement := current.Pending != nil && move.replacesAutomaticDestination(*current.Pending)
	if current.Claim != move.Previous || (current.Pending != nil && !move.matchesPending(*current.Pending) && !replacement) ||
		(current.Fenced != nil && current.Fenced.Handoff.ID == move.ID) {
		return ErrOwnershipConflict
	}
	if current.Pending != nil && *current.Pending == move {
		return s.authorizeHAHandoff(ctx, move, revision)
	}
	checks, err := s.haHandoffAuthorization(ctx, move)
	if err != nil {
		return err
	}
	if current.Pending == nil || replacement {
		placement, err := s.allowHostPlacement(ctx, move.Previous.VM.ClusterID, move.Destination.NodeID)
		if err != nil {
			return err
		}
		checks = append(checks, placement)
	}
	if move.HAPlacement && (current.Pending == nil || replacement) {
		placement, placementChecks, err := s.chooseHAPlacement(ctx, move.Previous.VM, move.HAAutomatic)
		if err != nil {
			return err
		}
		if placement.Destination == nil || *placement.Destination != move.Destination || placement.ApprovalID != move.HAApproval {
			return ErrHAPlacementChanged
		}
		checks = append(checks, placementChecks...)
	} else {
		capacityChecks, err := s.checkHATakeoverCapacity(ctx, move)
		if err != nil {
			return err
		}
		checks = append(checks, capacityChecks...)
	}
	current.Pending = &move
	committed, err := s.write(ctx, current, revision, checks...)
	if err != nil {
		return err
	}
	if committed {
		return nil
	}
	// A concurrent retry of the same operation can already have reserved or
	// finished it. Never adopt another destination or a different approval.
	current, revision, err = s.read(ctx, move.Previous.VM)
	if err != nil {
		return err
	}
	if current.completed(move) {
		return nil
	}
	if current.Claim == move.Previous && current.Pending != nil && *current.Pending == move {
		return s.authorizeHAHandoff(ctx, move, revision)
	}
	return ErrHAHandoffBlocked
}

func (s *OwnershipStore) haHandoffConditions(ctx context.Context, move Handoff) ([]clientv3.Cmp, error) {
	checks, err := s.haHandoffAuthorization(ctx, move)
	if err != nil {
		return nil, err
	}
	capacity, err := s.checkHATakeoverCapacity(ctx, move)
	if err != nil {
		return nil, err
	}
	return append(checks, capacity...), nil
}

func (s *OwnershipStore) haHandoffAuthorization(ctx context.Context, move Handoff) ([]clientv3.Cmp, error) {
	vm := move.Previous.VM
	key := haProtectionKey(vm)
	policy, revision, err := s.readEffectiveHAProtection(ctx, vm)
	if err != nil {
		return nil, err
	}
	if policy.OperationID != move.HAApproval || policy.Plan == nil || policy.Plan.Source != move.Previous ||
		(move.HAAutomatic && !policy.Plan.Automatic) || !slices.Contains(policy.Plan.Destinations, move.Destination.NodeID) {
		return nil, ErrHAProtectionConflict
	}
	destination := hostPresenceKey(vm.ClusterID, move.Destination.NodeID)
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	boot, lease, err := readHostPresence(probe, s.kv, s.clusterID, destination, move.Destination.NodeID)
	if err != nil {
		return nil, err
	}
	if boot != move.Destination || lease == clientv3.NoLease {
		return nil, ErrHADestinationUnconfirmed
	}
	value, err := json.Marshal(boot)
	if err != nil {
		return nil, err
	}
	source := hostPresenceKey(vm.ClusterID, move.Previous.Owner.NodeID)
	return []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(key), "=", revision),
		clientv3.Compare(clientv3.Version(source), "=", 0),
		noHostRestartGuard(vm.ClusterID, move.Previous.Owner),
		clientv3.Compare(clientv3.LeaseValue(destination), "=", int64(lease)),
		clientv3.Compare(clientv3.Value(destination), "=", string(value)),
	}, nil
}

func (s *OwnershipStore) authorizeHAHandoff(ctx context.Context, move Handoff, revision int64, extra ...clientv3.Cmp) error {
	checks, err := s.haHandoffConditions(ctx, move)
	if err != nil {
		return err
	}
	key := move.Previous.VM.key()
	checks = append(checks, extra...)
	checks = append(checks, clientv3.Compare(clientv3.ModRevision(key), "=", revision))
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := s.kv.Txn(probe).If(checks...).Then(clientv3.OpGet(key)).Commit()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return ErrConsensusIdentity
	}
	if !result.Succeeded {
		return ErrHAHandoffBlocked
	}
	return nil
}
