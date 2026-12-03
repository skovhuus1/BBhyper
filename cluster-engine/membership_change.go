package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

// Change persists an immutable reservation before making an etcd membership
// call. The same action can recover a lost response and replay its receipt.
func (c *MembershipController) Change(ctx context.Context, action MembershipAction) (MembershipReceipt, error) {
	return c.change(ctx, action, false)
}

// Recover checks the Raft reservation and previous result before allowing an
// automatic retry. An existing unchanged reservation needs explicit approval.
func (c *MembershipController) Recover(ctx context.Context, action MembershipAction) (MembershipReceipt, error) {
	return c.change(ctx, action, true)
}

func (c *MembershipController) change(ctx context.Context, action MembershipAction, recoverOnly bool) (MembershipReceipt, error) {
	if action.Kind == AddLearner {
		action.PeerURL = normalizedPeerURL(action.PeerURL)
	}
	if !action.valid() {
		return MembershipReceipt{}, ErrMembershipConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	if err := c.verifyLeader(ctx); err != nil {
		return MembershipReceipt{}, err
	}
	if err := c.verifyAuthorization(ctx); err != nil {
		return MembershipReceipt{}, err
	}
	session, err := concurrency.NewSession(c.client, concurrency.WithContext(ctx), concurrency.WithTTL(45))
	if err != nil {
		return MembershipReceipt{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	mutex := concurrency.NewMutex(session, c.prefix+"lock")
	uncertain := false
	defer func() {
		if uncertain {
			// A possibly delivered RPC keeps its reservation and the lock
			// outlives the RPC deadline. A later owner can inspect the result.
			session.Orphan()
		} else {
			_ = session.Close()
		}
	}()
	if err := mutex.TryLock(ctx); err != nil {
		if errors.Is(err, concurrency.ErrLocked) {
			return MembershipReceipt{}, ErrMembershipPending
		}
		return MembershipReceipt{}, fmt.Errorf("acquire the quorum membership lock: %w", err)
	}
	if receipt, err := c.receipt(ctx, action); receipt != nil || err != nil {
		if err != nil {
			return MembershipReceipt{}, err
		}
		return *receipt, nil
	}
	pending, revision, err := c.readPending(ctx)
	if err != nil {
		return MembershipReceipt{}, err
	}
	if pending != nil && *pending != action {
		return MembershipReceipt{}, fmt.Errorf("%w (%s)", ErrMembershipPending, pending.ID)
	}
	members, err := c.members(ctx)
	if err != nil {
		return MembershipReceipt{}, err
	}
	if pending == nil {
		if err := admitMembershipAction(action, members); err != nil {
			return MembershipReceipt{}, err
		}
		reserved, err := json.Marshal(action)
		if err != nil {
			return MembershipReceipt{}, err
		}
		revision, err = c.membershipWrite(ctx, mutex, 0, clientv3.OpPut(c.prefix+"pending", string(reserved)))
		if err != nil {
			return MembershipReceipt{}, err
		}
	}
	id := completedMember(action, members)
	if id == "" {
		if pending != nil && recoverOnly {
			return MembershipReceipt{}, ErrMembershipPending
		}
		if err := admitMembershipAction(action, members); err != nil {
			return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, err)
		}
		if err := c.verifyLeader(ctx); err != nil {
			return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, err)
		}
		owned, err := c.client.Txn(ctx).If(mutex.IsOwner(),
			clientv3.Compare(clientv3.ModRevision(c.prefix+"pending"), "=", revision)).
			Then(clientv3.OpGet(c.prefix + "pending")).Commit()
		if err != nil {
			return MembershipReceipt{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if err := c.verifyHeader(owned.Header); err != nil {
			return MembershipReceipt{}, err
		}
		if !owned.Succeeded || session.Ctx().Err() != nil {
			return MembershipReceipt{}, ErrMembershipPending
		}
		uncertain = true
		rpcErr := c.applyMembership(ctx, action)
		if errors.Is(rpcErr, ErrConsensusIdentity) {
			return MembershipReceipt{}, rpcErr
		}
		members, err = c.members(ctx)
		if err != nil {
			return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, err)
		}
		id = completedMember(action, members)
		if id == "" {
			if definitiveMembershipRejection(rpcErr) {
				if _, err := c.membershipWrite(ctx, mutex, revision, clientv3.OpDelete(c.prefix+"pending")); err != nil {
					return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, err)
				}
				uncertain = false
				return MembershipReceipt{}, rpcErr
			}
			if rpcErr == nil {
				rpcErr = ErrMembershipConflict
			}
			return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, rpcErr)
		}
	}
	receipt := MembershipReceipt{Action: action, MemberID: id}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return MembershipReceipt{}, err
	}
	if _, err := c.membershipWrite(ctx, mutex, revision, clientv3.OpPut(c.receiptKey(action), string(raw)),
		clientv3.OpDelete(c.prefix+"pending")); err != nil {
		return MembershipReceipt{}, fmt.Errorf("%w (%s): %w", ErrMembershipPending, action.ID, err)
	}
	uncertain = false
	return receipt, nil
}

func admitMembershipAction(action MembershipAction, members []QuorumMember) error {
	member, present := targetMember(action, members)
	switch action.Kind {
	case AddLearner:
		if present {
			return ErrMembershipConflict
		}
	case PromoteLearner:
		if !present || !member.Learner {
			return ErrMembershipConflict
		}
		if member.Name == "" {
			return ErrMemberNotReady
		}
	case RemoveMember:
		if !present {
			return ErrMembershipConflict
		}
		if !member.Learner && countVoters(members) <= 3 {
			return ErrMembershipUnsafe
		}
	}
	return nil
}

func completedMember(action MembershipAction, members []QuorumMember) string {
	member, present := targetMember(action, members)
	switch action.Kind {
	case AddLearner:
		if present && member.Learner {
			return member.ID
		}
	case PromoteLearner:
		if present && !member.Learner {
			return member.ID
		}
	case RemoveMember:
		if !present {
			return action.MemberID
		}
	}
	return ""
}

func targetMember(action MembershipAction, members []QuorumMember) (QuorumMember, bool) {
	for _, member := range members {
		if (action.MemberID != "" && action.MemberID == member.ID) ||
			(action.PeerURL != "" && slices.Contains(member.PeerURLs, action.PeerURL)) {
			return member, true
		}
	}
	return QuorumMember{}, false
}

func (c *MembershipController) applyMembership(ctx context.Context, action MembershipAction) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	id, _ := membershipID(action.MemberID)
	switch action.Kind {
	case AddLearner:
		result, err := c.client.MemberAddAsLearner(ctx, []string{action.PeerURL})
		if err != nil {
			return err
		}
		return c.verifyHeader(result.Header)
	case PromoteLearner:
		result, err := c.client.MemberPromote(ctx, id)
		if errors.Is(err, rpctypes.ErrMemberLearnerNotReady) {
			return ErrMemberNotReady
		}
		if err != nil {
			return err
		}
		return c.verifyHeader(result.Header)
	case RemoveMember:
		result, err := c.client.MemberRemove(ctx, id)
		if err != nil {
			return err
		}
		return c.verifyHeader(result.Header)
	default:
		return ErrMembershipConflict
	}
}

func definitiveMembershipRejection(err error) bool {
	return errors.Is(err, ErrMemberNotReady) || errors.Is(err, rpctypes.ErrTooManyLearners) ||
		errors.Is(err, rpctypes.ErrMemberNotEnoughStarted) || errors.Is(err, rpctypes.ErrPermissionDenied) ||
		errors.Is(err, rpctypes.ErrUnhealthy)
}

func (c *MembershipController) readPending(ctx context.Context) (*MembershipAction, int64, error) {
	var pending MembershipAction
	revision, err := c.readMembershipRecord(ctx, c.prefix+"pending", &pending)
	if revision == 0 || err != nil {
		return nil, 0, err
	}
	if !pending.valid() {
		return nil, 0, ErrMembershipConflict
	}
	return &pending, revision, nil
}

func (c *MembershipController) receipt(ctx context.Context, action MembershipAction) (*MembershipReceipt, error) {
	var receipt MembershipReceipt
	revision, err := c.readMembershipRecord(ctx, c.receiptKey(action), &receipt)
	if revision == 0 || err != nil {
		return nil, err
	}
	_, valid := membershipID(receipt.MemberID)
	if receipt.Action != action || !valid || (action.MemberID != "" && action.MemberID != receipt.MemberID) {
		return nil, ErrMembershipConflict
	}
	return &receipt, nil
}

func (c *MembershipController) receiptKey(action MembershipAction) string {
	return c.prefix + "receipts/" + action.ID
}

func (c *MembershipController) readMembershipRecord(ctx context.Context, key string, into any) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	record, err := c.client.Get(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if err := c.verifyHeader(record.Header); err != nil {
		return 0, err
	}
	if len(record.Kvs) == 0 {
		return 0, nil
	}
	value := record.Kvs[0]
	if len(record.Kvs) != 1 || value.Lease != 0 || value.ModRevision <= 0 ||
		len(value.Value) > 2048 || json.Unmarshal(value.Value, into) != nil {
		return 0, ErrMembershipConflict
	}
	return value.ModRevision, nil
}

func (c *MembershipController) membershipWrite(ctx context.Context, mutex *concurrency.Mutex, revision int64, changes ...clientv3.Op) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := c.client.Txn(ctx).If(mutex.IsOwner(),
		clientv3.Compare(clientv3.ModRevision(c.prefix+"pending"), "=", revision)).Then(changes...).Commit()
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if err := c.verifyHeader(result.Header); err != nil {
		return 0, err
	}
	if !result.Succeeded {
		return 0, ErrMembershipPending
	}
	return result.Header.Revision, nil
}
