package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const (
	haGuestCheckPrefix  = "/bbhyper/v1/ha-guest-checks/"
	haGuestCheckBatch   = 8
	haGuestCheckTimeout = 2 * time.Minute

	HAGuestResponsive  = "responsive"
	HAGuestTimedOut    = "timed_out"
	HAGuestInterrupted = "interrupted"
)

var haGuestInvocation = regexp.MustCompile(`^[a-f0-9]{32}$`)

type HAGuestCheck struct {
	State     string    `json:"state"`
	CheckedAt time.Time `json:"checkedAt"`
}

type HAGuestCheckTarget struct {
	InvocationID string `json:"invocationId"`
}

type pendingHAGuestCheck struct {
	Event  HAFailoverEvent    `json:"event"`
	Target HAGuestCheckTarget `json:"target"`
}

type HAGuestProbe func(context.Context, Claim, HAGuestCheckTarget) (string, error)

func (check HAGuestCheck) valid(started time.Time) bool {
	return (check.State == HAGuestResponsive || check.State == HAGuestTimedOut || check.State == HAGuestInterrupted) &&
		!check.CheckedAt.IsZero() && !check.CheckedAt.Before(started) && check.CheckedAt.Year() < 10000
}

func (event HAFailoverEvent) guestCheckKey() string {
	return haGuestCheckPrefix + strings.TrimPrefix(event.key(), haEventPrefix)
}

func (target HAGuestCheckTarget) valid() bool {
	return target.InvocationID != strings.Repeat("0", 32) && haGuestInvocation.MatchString(target.InvocationID)
}

func (s *OwnershipStore) reconcileGuestChecks(ctx context.Context, clusterID string, node NodeBoot, after int64, probe HAGuestProbe) (int64, error) {
	if !uuidPattern.MatchString(clusterID) || !node.valid() || after < 0 || after == math.MaxInt64 || probe == nil {
		return after, ErrHAProtectionInvalid
	}
	prefix := haGuestCheckPrefix + clusterID + "/" + node.NodeID + "/"
	result, err := s.kv.Get(ctx, prefix, clientv3.WithPrefix(), clientv3.WithMinCreateRev(after+1),
		clientv3.WithSort(clientv3.SortByCreateRevision, clientv3.SortAscend), clientv3.WithLimit(haGuestCheckBatch))
	if err != nil {
		return after, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || len(result.Kvs) > haGuestCheckBatch {
		return after, ErrConsensusIdentity
	}
	type work struct {
		check    pendingHAGuestCheck
		revision int64
	}
	batch := make([]work, 0, len(result.Kvs))
	last := after
	for _, kv := range result.Kvs {
		var check pendingHAGuestCheck
		if kv == nil || kv.CreateRevision <= last || kv.CreateRevision != kv.ModRevision || kv.Version != 1 || kv.Lease != 0 ||
			len(kv.Value) > 2048 || json.Unmarshal(kv.Value, &check) != nil || !check.Event.Valid() ||
			check.Event.GuestCheck != nil || !check.Target.valid() || string(kv.Key) != check.Event.guestCheckKey() ||
			check.Event.Handoff.Destination.NodeID != node.NodeID || check.Event.Handoff.Previous.VM.ClusterID != clusterID {
			return after, ErrHAProtectionConflict
		}
		batch = append(batch, work{check, kv.ModRevision})
		last = kv.CreateRevision
	}
	reports := make(chan error, len(batch))
	for _, item := range batch {
		go func() { reports <- s.reconcileGuestCheck(ctx, node, item.check, item.revision, probe) }()
	}
	var resultErr error
	for range batch {
		resultErr = errors.Join(resultErr, <-reports)
	}
	if !result.More {
		last = 0
	}
	return last, resultErr
}

func (s *OwnershipStore) reconcileGuestCheck(ctx context.Context, node NodeBoot, check pendingHAGuestCheck, pendingRevision int64, probe HAGuestProbe) error {
	event := check.Event
	move := event.Handoff
	vm := move.Previous.VM
	current, ownerRevision, err := s.read(ctx, vm)
	if err != nil && !errors.Is(err, ErrOwnershipMissing) {
		return err
	}
	state := HAGuestInterrupted
	deadline := event.ConfirmedAt.Add(haGuestCheckTimeout)
	if node == move.Destination && current.completed(move) && current.HAStartConfirmed {
		state = HAGuestTimedOut
		if time.Now().Before(deadline) {
			attempt, cancel := context.WithDeadline(ctx, deadline)
			state, err = probe(attempt, current.Claim, check.Target)
			cancel()
			if err != nil {
				if time.Now().Before(deadline) {
					return err
				}
				state = HAGuestTimedOut
			}
		}
	}
	if state == "" {
		return nil
	}
	event.GuestCheck = &HAGuestCheck{State: state, CheckedAt: time.Now().UTC()}
	if !event.Valid() {
		return ErrHAProtectionInvalid
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	result, err := s.kv.Txn(ctx).If(
		clientv3.Compare(clientv3.ModRevision(vm.key()), "=", ownerRevision),
		clientv3.Compare(clientv3.ModRevision(event.guestCheckKey()), "=", pendingRevision),
		clientv3.Compare(clientv3.Version(event.key()), "=", 0),
	).Then(clientv3.OpPut(event.key(), string(body)), clientv3.OpDelete(event.guestCheckKey())).Commit()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return ErrConsensusIdentity
	}
	// A changed owner or concurrent report leaves the next pass to reconcile.
	return nil
}
