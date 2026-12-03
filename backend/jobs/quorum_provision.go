package jobs

import (
	"context"
	"crypto/subtle"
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

const ProvisionQuorumMember = "cluster.quorum.provision"

var ErrQuorumReservation = errors.New("quorum provisioning requires a completed reservation for this peer")

type QuorumProvisionJobInput struct {
	SourceJobID string `json:"sourceJobId"`
	ClusterID   string `json:"clusterId"`
	MemberID    string `json:"memberId"`
	NodeID      string `json:"nodeId"`
	PeerURL     string `json:"peerUrl"`
}

type quorumReservationReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func quorumReservation(ctx context.Context, db quorumReservationReader, organization, sourceID, hostID string) (QuorumProvisionJobInput, error) {
	input := QuorumProvisionJobInput{SourceJobID: sourceID}
	if err := db.QueryRow(ctx, "SELECT agent_id::text FROM host_connections WHERE id=$1 AND organization_id=$2",
		hostID, organization).Scan(&input.NodeID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return input, ErrNotFound
		}
		return input, err
	}
	var source cluster.MembershipRequest
	var reservation agent.QuorumMembershipResult
	err := db.QueryRow(ctx, `SELECT request,result FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 AND status='completed'`,
		sourceID, organization, ChangeQuorumMembership).Scan(&source, &reservation)
	if errors.Is(err, pgx.ErrNoRows) {
		return input, ErrQuorumReservation
	}
	if err != nil {
		return input, err
	}
	if source.ID != sourceID || !source.Valid() || source.Kind != cluster.AddLearner || !reservation.ValidFor(source) {
		return input, ErrQuorumReservation
	}
	input.ClusterID, input.MemberID, input.PeerURL = source.ClusterID, reservation.MemberID, source.PeerURL
	return input, nil
}

func (s *Service) QuorumCertificateRequest(ctx context.Context, actor auth.User, sourceID, hostID, id, clientURL string) (cluster.QuorumKeyRequest, error) {
	if !agent.ValidID(sourceID) || !agent.ValidID(hostID) || !agent.ValidID(id) || id == sourceID {
		return cluster.QuorumKeyRequest{}, ErrInvalid
	}
	input, err := quorumReservation(ctx, s.db, actor.OrganizationID, sourceID, hostID)
	if err != nil {
		return cluster.QuorumKeyRequest{}, err
	}
	request := cluster.QuorumKeyRequest{ID: id, ClusterID: input.ClusterID, NodeID: input.NodeID,
		MemberID: input.MemberID, PeerURL: input.PeerURL, ClientURL: clientURL}
	if !request.Valid() {
		return cluster.QuorumKeyRequest{}, ErrInvalid
	}
	return request, nil
}

func (s *Service) SubmitQuorumProvision(ctx context.Context, actor auth.User, sourceID, hostID, id string, bundle cluster.QuorumProvisionBundle) (Job, error) {
	if !agent.ValidID(sourceID) || !agent.ValidID(hostID) || !agent.ValidID(id) || id == sourceID {
		return Job{}, ErrInvalid
	}
	private, err := json.Marshal(bundle)
	if err != nil || len(private) > cluster.MaxQuorumProvision-1024 {
		return Job{}, ErrInvalid
	}
	defer clear(private)
	fingerprint := s.vault.QuorumJobFingerprint(id, private)
	var job Job
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		request, err := quorumReservation(ctx, tx, actor.OrganizationID, sourceID, hostID)
		if err != nil {
			return err
		}
		if !bundle.ValidFor(request.NodeID, request.ClusterID, request.PeerURL) {
			return ErrInvalid
		}
		var created bool
		job, created, err = enqueue(ctx, tx, actor, hostID, id, ProvisionQuorumMember, request)
		if err != nil {
			return err
		}
		if !created {
			var stored []byte
			if err := tx.QueryRow(ctx, "SELECT fingerprint FROM quorum_provision_credentials WHERE job_id=$1", id).Scan(&stored); err != nil {
				return err
			}
			if subtle.ConstantTimeCompare(stored, fingerprint[:]) != 1 {
				return ErrConflict
			}
			return nil
		}
		sealed, err := s.vault.Seal("quorum-provision:"+id, private)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO quorum_provision_credentials (job_id,fingerprint,ciphertext) VALUES ($1,$2,$3)", id, fingerprint[:], sealed)
		return err
	})
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && constraint.ConstraintName == "jobs_active_quorum_membership" {
		return Job{}, ErrQuorumMembershipBusy
	}
	return job, err
}

func (s *Service) ResumeQuorumProvision(ctx context.Context, actor auth.User, id string) error {
	return s.resumeRecoverableHostJob(ctx, actor, id, ProvisionQuorumMember, "", ErrQuorumMembershipResume)
}

func (s *Service) runQuorumProvision(ctx context.Context, job Job, lease string) (cluster.QuorumProvisionResult, error) {
	var result cluster.QuorumProvisionResult
	var input QuorumProvisionJobInput
	if json.Unmarshal(job.Request, &input) != nil || s.quorumProvision == nil {
		return result, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	if !agent.ValidID(input.NodeID) || !agent.ValidID(input.ClusterID) {
		return result, agent.VMError{Code: "quorum_provision_invalid"}
	}
	var sealed []byte
	if err := s.db.QueryRow(ctx, "SELECT ciphertext FROM quorum_provision_credentials WHERE job_id=$1", job.ID).Scan(&sealed); err != nil {
		return result, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	private, err := s.vault.Open("quorum-provision:"+job.ID, sealed)
	if err != nil {
		return result, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	defer clear(private)
	request := cluster.QuorumProvisionRequest{MemberID: input.MemberID}
	defer request.Clear()
	if json.Unmarshal(private, &request.Bundle) != nil || !request.Valid() ||
		!request.Bundle.ValidFor(input.NodeID, input.ClusterID, input.PeerURL) {
		return result, agent.VMError{Code: "quorum_provision_invalid"}
	}
	work, stop := context.WithTimeout(ctx, agent.QuorumProvisionTimeout+8*time.Second)
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	defer func() { stop(); <-heartbeat }()
	result, err = s.quorumProvision(work, job.OrganizationID, job.HostID, request)
	if err != nil {
		var httpError *agent.HTTPError
		if job.Attempts == 1 && errors.As(err, &httpError) && httpError.Status == http.StatusNotFound {
			return cluster.QuorumProvisionResult{}, agent.VMError{Code: "quorum_provision_agent"}
		}
		var agentError agent.VMError
		if errors.As(err, &agentError) && agentError.Code == "quorum_provision_invalid" {
			return cluster.QuorumProvisionResult{}, agentError
		}
		return cluster.QuorumProvisionResult{}, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	if !result.ValidFor(request) {
		return cluster.QuorumProvisionResult{}, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	if result.ErrorCode != "" {
		return result, agent.VMError{Code: result.ErrorCode}
	}
	if !result.Ready {
		return result, agent.VMError{Code: "quorum_provision_unconfirmed"}
	}
	return result, nil
}

func quorumProvisionFailure(err error) (string, bool) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		return failure.Code, failure.Code == "quorum_provision_unconfirmed"
	}
	return "quorum_provision_unconfirmed", true
}
