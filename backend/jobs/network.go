package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrPortGroupPreview = errors.New("port group preview is missing or expired")

type PortGroupPreview struct {
	agent.PortGroupPlan
	Token string `json:"previewToken"`
}

type previewReceipt struct {
	Plan      agent.PortGroupPlan
	ExpiresAt int64
}

func (s *Service) IssuePortGroupPreview(actor auth.User, hostID, id string, plan agent.PortGroupPlan) (PortGroupPreview, error) {
	body, err := json.Marshal(previewReceipt{Plan: plan, ExpiresAt: time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		return PortGroupPreview{}, err
	}
	signed, err := s.vault.Seal(previewScope(actor, hostID, id), body)
	if err != nil {
		return PortGroupPreview{}, err
	}
	return PortGroupPreview{PortGroupPlan: plan, Token: base64.RawURLEncoding.EncodeToString(signed)}, nil
}

func previewScope(actor auth.User, hostID, id string) string {
	return "port-group-preview:" + actor.OrganizationID + ":" + actor.ID + ":" + hostID + ":" + id
}

func (s *Service) validPortGroupPreview(actor auth.User, hostID, id string, preview PortGroupPreview) bool {
	if len(preview.Token) < 1 || len(preview.Token) > 1024 {
		return false
	}
	ciphertext, err := base64.RawURLEncoding.Strict().DecodeString(preview.Token)
	if err != nil {
		return false
	}
	body, err := s.vault.Open(previewScope(actor, hostID, id), ciphertext)
	if err != nil {
		return false
	}
	var receipt previewReceipt
	return json.Unmarshal(body, &receipt) == nil && receipt.Plan == preview.PortGroupPlan && receipt.ExpiresAt >= time.Now().Unix()
}

func (s *Service) SubmitPortGroup(ctx context.Context, actor auth.User, hostID, id string, preview PortGroupPreview) (Job, error) {
	plan := preview.PortGroupPlan
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !plan.Valid() || plan.Shared {
		return Job{}, ErrInvalid
	}
	var job Job
	kind := CreatePortGroup
	switch plan.Action {
	case "rename":
		kind = RenamePortGroup
	case "remove":
		kind = RemovePortGroup
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, hostID, id, kind, plan)
		if err != nil {
			return err
		}
		if created && !s.validPortGroupPreview(actor, hostID, id, preview) {
			return ErrPortGroupPreview
		}
		if created {
			return lockPortGroup(ctx, tx, actor.OrganizationID, id, hostID, plan.VLAN, false)
		}
		return nil
	})
	return job, err
}

func (s *Service) changePortGroup(ctx context.Context, job Job) (any, error) {
	var plan agent.PortGroupPlan
	if err := json.Unmarshal(job.Request, &plan); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	result, err := s.applyPortGroup(ctx, job.OrganizationID, job.HostID, job.ID, plan)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func portGroupJob(kind string) bool {
	return kind == CreatePortGroup || kind == RenamePortGroup || kind == RemovePortGroup
}
