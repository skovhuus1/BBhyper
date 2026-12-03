package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	"virtualization-platform/cluster-engine"
)

const QuorumMembershipTimeout = 32 * time.Second

type QuorumMembershipCommand struct {
	cluster.MembershipRequest
	RecoverOnly bool `json:"recoverOnly,omitempty"`
}

type QuorumMembershipResult struct {
	ClusterID string `json:"clusterId"`
	cluster.MembershipReceipt
}

func (r QuorumMembershipResult) ValidFor(request cluster.MembershipRequest) bool {
	return r.ClusterID == request.ClusterID && r.MembershipReceipt.ValidFor(request.MembershipAction)
}

func quorumMembershipHandler(agentID string,
	change func(context.Context, string, cluster.MembershipRequest, bool) (cluster.MembershipReceipt, error),
) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_quorum_membership",
		func(ctx context.Context, _ string, command QuorumMembershipCommand) (QuorumMembershipResult, error) {
			receipt, err := change(ctx, agentID, command.MembershipRequest, command.RecoverOnly)
			if err != nil {
				return QuorumMembershipResult{}, quorumMembershipError(err)
			}
			result := QuorumMembershipResult{ClusterID: command.ClusterID, MembershipReceipt: receipt}
			if !result.ValidFor(command.MembershipRequest) {
				return QuorumMembershipResult{}, VMError{"quorum_membership_unconfirmed"}
			}
			return result, nil
		},
		func(id string, input QuorumMembershipCommand) bool { return id == agentID && input.Valid() },
		QuorumMembershipTimeout)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"quorum_membership_denied"})
			return
		}
		handler(w, r)
	}
}

func quorumMembershipError(err error) VMError {
	switch {
	case errors.Is(err, cluster.ErrMembershipPending):
		return VMError{"quorum_membership_unconfirmed"}
	case errors.Is(err, cluster.ErrHostMembershipDisabled), errors.Is(err, cluster.ErrConsensusIdentity):
		return VMError{"quorum_membership_disabled"}
	case errors.Is(err, cluster.ErrMembershipAuthorization), errors.Is(err, rpctypes.ErrPermissionDenied):
		return VMError{"quorum_membership_denied"}
	case errors.Is(err, cluster.ErrMembershipUnsafe):
		return VMError{"quorum_membership_unsafe"}
	case errors.Is(err, cluster.ErrMemberNotReady):
		return VMError{"quorum_member_not_ready"}
	case errors.Is(err, cluster.ErrMembershipConflict):
		return VMError{"quorum_membership_conflict"}
	case errors.Is(err, rpctypes.ErrTooManyLearners):
		return VMError{"quorum_membership_learner_limit"}
	case errors.Is(err, rpctypes.ErrUnhealthy), errors.Is(err, rpctypes.ErrMemberNotEnoughStarted):
		return VMError{"quorum_membership_unhealthy"}
	default:
		return VMError{"quorum_membership_unconfirmed"}
	}
}

func (c *Client) ChangeQuorumMembership(ctx context.Context, agentID string, command QuorumMembershipCommand) (QuorumMembershipResult, error) {
	var result QuorumMembershipResult
	if !ValidID(agentID) || !command.Valid() {
		return result, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, QuorumMembershipTimeout+5*time.Second)
	defer cancel()
	err := c.jsonOperation(ctx, agentID, "/v1/quorum-membership/"+agentID, command, &result)
	if err != nil {
		return QuorumMembershipResult{}, err
	}
	if !result.ValidFor(command.MembershipRequest) {
		return QuorumMembershipResult{}, ErrProtocol
	}
	return result, nil
}
