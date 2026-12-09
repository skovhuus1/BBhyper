package inventory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/network-engine"
)

const PortMirrorPermission = "network.mirrors.manage"

var (
	ErrPortMirrorPreview = errors.New("port mirror preview is missing or expired")
	ErrPortMirrorAudit   = errors.New("could not record the port mirror change")
)

type PortMirrorPreview struct {
	network.PortMirrorPlan
	Token string `json:"previewToken"`
}

type portMirrorApproval struct {
	Plan      network.PortMirrorPlan
	ExpiresAt int64
}

func portMirrorScope(actor auth.User, host, mirror string) string {
	return "port-mirror-preview:" + actor.OrganizationID + ":" + actor.ID + ":" + host + ":" + mirror
}

func (s *Service) ListPortMirrors(ctx context.Context, actor auth.User, host string) ([]network.PortMirrorPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, agentID, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.ListPortMirrors(ctx, agentID)
}

func (s *Service) PreviewPortMirror(ctx context.Context, actor auth.User, host string, request network.PortMirror) (PortMirrorPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, agentID, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return PortMirrorPreview{}, err
	}
	defer client.Close()
	if err := s.requirePortMirrorEndpoints(ctx, actor, host, request); err != nil {
		return PortMirrorPreview{}, err
	}
	plan, err := client.PreviewPortMirror(ctx, agentID, request)
	if err != nil {
		return PortMirrorPreview{}, err
	}
	body, err := json.Marshal(portMirrorApproval{Plan: plan, ExpiresAt: time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		return PortMirrorPreview{}, err
	}
	sealed, err := s.vault.Seal(portMirrorScope(actor, host, plan.ID), body)
	if err != nil {
		return PortMirrorPreview{}, err
	}
	return PortMirrorPreview{PortMirrorPlan: plan, Token: base64.RawURLEncoding.EncodeToString(sealed)}, nil
}

func (s *Service) validPortMirrorPreview(actor auth.User, host string, preview PortMirrorPreview) bool {
	if !preview.PortMirrorPlan.Valid() || preview.Token == "" || len(preview.Token) > 4096 {
		return false
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(preview.Token)
	if err != nil {
		return false
	}
	body, err := s.vault.Open(portMirrorScope(actor, host, preview.ID), sealed)
	if err != nil {
		return false
	}
	var approval portMirrorApproval
	return json.Unmarshal(body, &approval) == nil && approval.ExpiresAt >= time.Now().Unix() && approval.Plan == preview.PortMirrorPlan
}

func (s *Service) ApplyPortMirror(ctx context.Context, actor auth.User, host string, preview PortMirrorPreview) error {
	if !s.validPortMirrorPreview(actor, host, preview) {
		return ErrPortMirrorPreview
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	client, agentID, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if err := s.requirePortMirrorEndpoints(ctx, actor, host, preview.PortMirror); err != nil {
		return err
	}
	return s.auditPortMirrorChange(ctx, actor, preview.ID, "network.mirror.start", func() error {
		return client.ApplyPortMirror(ctx, agentID, preview.PortMirrorPlan)
	})
}

func (s *Service) StopPortMirror(ctx context.Context, actor auth.User, host, mirror string) error {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	client, agentID, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return err
	}
	defer client.Close()
	return s.auditPortMirrorChange(ctx, actor, mirror, "network.mirror.stop", func() error {
		return client.StopPortMirror(ctx, agentID, mirror)
	})
}

func (s *Service) requirePortMirrorEndpoints(ctx context.Context, actor auth.User, host string, request network.PortMirror) error {
	var adapters int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.present AND r.observation_valid
		AND r.external_id IN ($3,$4) AND r.observed_state->>'status'='running'`,
		actor.OrganizationID, host, request.SourceVM, request.AnalyzerVM).Scan(&adapters)
	if err != nil {
		return err
	}
	if adapters != 2 {
		return agent.VMError{Code: "port_mirror_adapter_unavailable"}
	}
	return nil
}

func (s *Service) auditPortMirrorChange(ctx context.Context, actor auth.User, mirror, action string, change func() error) error {
	var auditID string
	if err := s.db.QueryRow(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'requested') RETURNING id::text`,
		actor.OrganizationID, actor.ID, mirror, action).Scan(&auditID); err != nil {
		return errors.Join(ErrPortMirrorAudit, err)
	}
	err := change()
	result := "confirmed"
	if err != nil {
		result = "unconfirmed"
		var rejection agent.VMError
		if errors.As(err, &rejection) {
			switch rejection.Code {
			case "invalid_port_mirror", "port_mirror_adapter_unavailable", "port_mirror_changed", "port_mirror_conflict", "port_mirror_stopped", "host_busy":
				result = "rejected"
			}
		}
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, auditErr := s.db.Exec(auditCtx, "UPDATE audit_logs SET result=$2 WHERE id=$1", auditID, result); auditErr != nil {
		return errors.Join(err, ErrPortMirrorAudit, auditErr)
	}
	return err
}
