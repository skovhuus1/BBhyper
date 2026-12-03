package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
)

const ChangeQuorumMembership = "cluster.quorum.membership"
const quorumMembershipRecovery = "quorum_membership_recovery"

var (
	ErrQuorumMembershipBusy   = errors.New("quorum membership already has an outstanding job")
	ErrQuorumMembershipResume = errors.New("the quorum membership job does not await approval")
)

func (s *Service) SubmitQuorumMembership(ctx context.Context, actor auth.User, hostID string, request cluster.MembershipRequest) (Job, error) {
	if !agent.ValidID(hostID) || !request.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM host_connections WHERE id=$1 AND organization_id=$2)",
			hostID, actor.OrganizationID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		var err error
		job, _, err = enqueue(ctx, tx, actor, hostID, request.ID, ChangeQuorumMembership, request)
		return err
	})
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && constraint.ConstraintName == "jobs_active_quorum_membership" {
		return Job{}, ErrQuorumMembershipBusy
	}
	return job, err
}

func (s *Service) ResumeQuorumMembership(ctx context.Context, actor auth.User, id string) error {
	return s.resumeRecoverableHostJob(ctx, actor, id, ChangeQuorumMembership, quorumMembershipRecovery, ErrQuorumMembershipResume)
}

func (s *Service) runQuorumMembership(ctx context.Context, job Job) (agent.QuorumMembershipResult, error) {
	var request cluster.MembershipRequest
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || request.ID != job.ID {
		return agent.QuorumMembershipResult{}, agent.VMError{Code: "invalid_quorum_membership"}
	}
	if s.quorumMembership == nil {
		return agent.QuorumMembershipResult{}, agent.VMError{Code: "quorum_membership_unconfirmed"}
	}
	work, cancel := context.WithTimeout(ctx, agent.QuorumMembershipTimeout+6*time.Second)
	defer cancel()
	result, err := s.quorumMembership(work, job.OrganizationID, job.HostID,
		agent.QuorumMembershipCommand{MembershipRequest: request, RecoverOnly: job.Attempts > 1})
	if err != nil {
		// If another attempt may have reached Raft, a later configuration or
		// transport failure cannot determine its result.
		var failure agent.VMError
		fresh := job.Attempts == 1 && job.Phase != quorumMembershipRecovery
		if errors.As(err, &failure) {
			switch failure.Code {
			case "quorum_membership_conflict", "quorum_membership_unsafe", "quorum_member_not_ready",
				"quorum_membership_learner_limit", "quorum_membership_unhealthy":
				return agent.QuorumMembershipResult{}, failure
			case "quorum_membership_disabled", "quorum_membership_denied":
				if fresh {
					return agent.QuorumMembershipResult{}, failure
				}
			}
		}
		var response *agent.HTTPError
		if fresh && errors.As(err, &response) && response.Status == http.StatusNotFound {
			return agent.QuorumMembershipResult{}, agent.VMError{Code: "quorum_membership_disabled"}
		}
		return agent.QuorumMembershipResult{}, agent.VMError{Code: "quorum_membership_unconfirmed"}
	}
	if !result.ValidFor(request) {
		return agent.QuorumMembershipResult{}, agent.VMError{Code: "quorum_membership_unconfirmed"}
	}
	return result, nil
}

func quorumMembershipFailure(err error) (string, bool) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		return failure.Code, failure.Code == "quorum_membership_unconfirmed"
	}
	return "quorum_membership_unconfirmed", true
}
