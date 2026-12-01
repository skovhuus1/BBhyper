package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/network-engine"
)

const (
	ChangeVXLAN   = "network.vxlan.change"
	vxlanPeer     = "vxlan_peer"
	vxlanRollback = "vxlan_rollback"
	vxlanVerify   = "vxlan_verify"
)

type VXLANWorkerOperations struct {
	Apply   func(context.Context, string, string, string, network.VXLANPlan) error
	Inspect func(context.Context, string, string, string, uint16) (network.VXLANObservation, error)
}

var (
	ErrVXLANPreview = errors.New("VXLAN preview is missing or expired")
	ErrVXLANBusy    = errors.New("an endpoint is reserved by another VXLAN job")
	ErrVXLANResume  = errors.New("the VXLAN job does not require recovery")
)

type VXLANEndpoint struct {
	HostID string `json:"hostId"`
	network.VXLANPreview
}

type VXLANPair struct {
	Name   string        `json:"name"`
	First  VXLANEndpoint `json:"first"`
	Second VXLANEndpoint `json:"second"`
	Remove bool          `json:"remove,omitempty"`
}

func NewVXLANPair(first, second VXLANEndpoint, remove bool) (VXLANPair, error) {
	pair := VXLANPair{First: first, Second: second, Remove: remove}
	vni, valid := pair.reciprocal()
	if !valid {
		return VXLANPair{}, agent.VMError{Code: "vxlan_endpoints_conflict"}
	}
	pair.Name = fmt.Sprintf("VXLAN %d", vni)
	return pair, nil
}

func (p VXLANPair) reciprocal() (uint32, bool) {
	if !agent.ValidID(p.First.HostID) || !agent.ValidID(p.Second.HostID) || p.First.HostID == p.Second.HostID ||
		!p.First.Valid() || !p.Second.Valid() || !p.First.ValidUnderlay() || !p.Second.ValidUnderlay() {
		return 0, false
	}
	a, b := p.First.After, p.Second.After
	if p.Remove {
		if a != nil || b != nil {
			return 0, false
		}
		a, b = p.First.Before, p.Second.Before
	} else {
		for _, end := range []VXLANEndpoint{p.First, p.Second} {
			if end.Before != nil && (end.After == nil || *end.Before != *end.After) {
				return 0, false
			}
		}
	}
	if a == nil || b == nil || a.VNI != b.VNI || a.Local != b.Peer || a.Peer != b.Local {
		return 0, false
	}
	return a.VNI, true
}

func (p VXLANPair) valid() bool {
	vni, valid := p.reciprocal()
	return valid && p.Name == fmt.Sprintf("VXLAN %d", vni)
}

type VXLANPreview struct {
	VXLANPair
	Token string `json:"previewToken"`
}

type vxlanPreviewReceipt struct {
	Pair      VXLANPair
	ExpiresAt int64
}

func vxlanPreviewScope(actor auth.User, id string) string {
	return "vxlan-preview:" + actor.OrganizationID + ":" + actor.ID + ":" + id
}

func (s *Service) IssueVXLANPreview(actor auth.User, id string, pair VXLANPair) (VXLANPreview, error) {
	body, err := json.Marshal(vxlanPreviewReceipt{Pair: pair, ExpiresAt: time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		return VXLANPreview{}, err
	}
	sealed, err := s.vault.Seal(vxlanPreviewScope(actor, id), body)
	if err != nil {
		return VXLANPreview{}, err
	}
	return VXLANPreview{VXLANPair: pair, Token: base64.RawURLEncoding.EncodeToString(sealed)}, nil
}

func (s *Service) SubmitVXLAN(ctx context.Context, actor auth.User, id, token string) (Job, error) {
	if !agent.ValidID(id) || len(token) == 0 || len(token) > 4096 {
		return Job{}, ErrVXLANPreview
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return Job{}, ErrVXLANPreview
	}
	body, err := s.vault.Open(vxlanPreviewScope(actor, id), sealed)
	if err != nil {
		return Job{}, ErrVXLANPreview
	}
	var receipt vxlanPreviewReceipt
	if json.Unmarshal(body, &receipt) != nil || !receipt.Pair.valid() {
		return Job{}, ErrVXLANPreview
	}
	pair := receipt.Pair
	var job Job
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for _, endpoint := range []VXLANEndpoint{pair.First, pair.Second} {
			if err := requireHost(ctx, tx, actor.OrganizationID, endpoint.HostID); err != nil {
				return err
			}
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, pair.First.HostID, id, ChangeVXLAN, pair)
		if err != nil || !created {
			return err
		}
		if receipt.ExpiresAt < time.Now().Unix() {
			return ErrVXLANPreview
		}
		_, err = tx.Exec(ctx, `INSERT INTO vxlan_endpoint_reservations (job_id,host_id,vlan)
			SELECT $1,endpoint.host_id,endpoint.vlan FROM (VALUES ($2::uuid,$3::int),($4::uuid,$5::int)) endpoint(host_id,vlan)
			ORDER BY endpoint.host_id,endpoint.vlan`, id, pair.First.HostID, int(pair.First.VLAN), pair.Second.HostID, int(pair.Second.VLAN))
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.Code == "23505" {
			return ErrVXLANBusy
		}
		return err
	})
	return job, err
}

func (s *Service) ResumeVXLAN(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now()
			WHERE id=$1 AND organization_id=$2 AND kind=$3 AND status='recovery_required'`, id, actor.OrganizationID, ChangeVXLAN)
		if err != nil {
			return err
		}
		if change.RowsAffected() == 0 {
			return ErrVXLANResume
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'network.vxlan.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

type vxlanPending struct{ phase string }

func (vxlanPending) Error() string { return "VXLAN operation continues on the next host" }

func (s *Service) changeVXLAN(ctx context.Context, job Job) (any, error) {
	var pair VXLANPair
	if json.Unmarshal(job.Request, &pair) != nil || !pair.valid() || job.HostID != pair.First.HostID {
		return nil, agent.VMError{Code: "invalid_vxlan"}
	}
	ctx, cancel := context.WithTimeout(ctx, 47*time.Second)
	defer cancel()
	switch job.Phase {
	case "":
		if err := s.applyVXLAN(ctx, job.OrganizationID, pair.First.HostID, job.ID, pair.First.VXLANPlan); err != nil {
			return nil, vxlanStepFailure(err)
		}
		return nil, vxlanPending{phase: vxlanPeer}
	case vxlanPeer:
		err := s.applyVXLAN(ctx, job.OrganizationID, pair.Second.HostID, job.ID, pair.Second.VXLANPlan)
		if err == nil {
			return nil, vxlanPending{phase: vxlanVerify}
		}
		var rejected agent.VMError
		if errors.As(err, &rejected) && rejected.Code == "vxlan_change_rejected" {
			return nil, vxlanPending{phase: vxlanRollback}
		}
		return nil, vxlanStepFailure(err)
	case vxlanVerify:
		check, probe := errgroup.WithContext(ctx)
		for _, end := range []VXLANEndpoint{pair.First, pair.Second} {
			check.Go(func() error { return s.verifyVXLANEndpoint(probe, job, end.HostID, end.VXLANPlan) })
		}
		if err := check.Wait(); err != nil {
			return nil, agent.VMError{Code: "vxlan_apply_unconfirmed"}
		}
		return pair, nil
	case vxlanRollback:
		inverse := pair.First.Inverse()
		if err := s.applyVXLAN(ctx, job.OrganizationID, pair.First.HostID, job.ID, inverse); err != nil {
			return nil, agent.VMError{Code: "vxlan_rollback_unconfirmed"}
		}
		if err := s.verifyVXLANEndpoint(ctx, job, pair.First.HostID, inverse); err != nil {
			return nil, agent.VMError{Code: "vxlan_rollback_unconfirmed"}
		}
		return nil, agent.VMError{Code: "vxlan_rolled_back"}
	default:
		return nil, agent.VMError{Code: "vxlan_apply_unconfirmed"}
	}
}

func (s *Service) verifyVXLANEndpoint(ctx context.Context, job Job, hostID string, plan network.VXLANPlan) error {
	value, err := s.inspectVXLAN(ctx, job.OrganizationID, hostID, job.ID, plan.VLAN)
	if err != nil {
		return err
	}
	if !plan.Confirmed(value) {
		return errors.New("the observed VXLAN configuration differs from the applied plan")
	}
	return nil
}

func vxlanStepFailure(err error) error {
	var failure agent.VMError
	if errors.As(err, &failure) && failure.Code == "vxlan_change_rejected" {
		return failure
	}
	return agent.VMError{Code: "vxlan_apply_unconfirmed"}
}

func (s *Service) deferVXLAN(ctx context.Context, job Job, lease, phase string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET phase=$3,status='queued',error_code='',attempts=0,
			available_at=now(),lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, phase)
		if err != nil || change.RowsAffected() == 0 {
			return err
		}
		return event(ctx, tx, job.ID, phase, "")
	})
}
