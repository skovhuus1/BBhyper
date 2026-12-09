package inventory

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/network-engine"
)

var ErrSharedLANAudit = errors.New("could not record the shared LAN change")

type SharedLANCommand struct {
	Action    string `json:"action"`
	ID        string `json:"id,omitempty"`
	agent.SharedLANApply
	PanelPeer netip.Addr `json:"-"`
}

func (request SharedLANCommand) Valid() bool {
	switch request.Action {
	case "apply":
		return request.ID == "" && request.SharedLANApply.Valid()
	case "confirm", "rollback":
		return agent.ValidID(request.ID) && request.VLAN == 0 && request.Revision == ""
	}
	return false
}

func (s *Service) SharedLANStatus(ctx context.Context, organization, host string) (network.SharedLANState, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return network.SharedLANState{}, err
	}
	defer client.Close()
	return client.SharedLANStatus(ctx, expected)
}

func (s *Service) PreviewSharedLAN(ctx context.Context, organization, host string, vlan uint16) (network.SharedLANPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return network.SharedLANPlan{}, err
	}
	defer client.Close()
	return client.PlanSharedLAN(ctx, expected, vlan)
}

func (s *Service) ChangeSharedLAN(ctx context.Context, user auth.User, host string, request SharedLANCommand) (network.SharedLANState, error) {
	if !request.Valid() {
		return network.SharedLANState{}, agent.VMError{Code: "invalid_shared_lan"}
	}
	client, expected, err := s.connectAgent(ctx, s.db, user.OrganizationID, host)
	if err != nil {
		return network.SharedLANState{}, err
	}
	defer client.Close()
	var auditID string
	if err := s.db.QueryRow(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'requested') RETURNING id::text`,
		user.OrganizationID, user.ID, host, "host.shared-lan."+request.Action).Scan(&auditID); err != nil {
		return network.SharedLANState{}, errors.Join(ErrSharedLANAudit, err)
	}
	var state network.SharedLANState
	switch request.Action {
	case "apply":
		state, err = client.ApplySharedLAN(ctx, expected, request.SharedLANApply)
	case "confirm":
		state, err = client.ConfirmSharedLAN(ctx, expected, request.ID, request.PanelPeer)
	case "rollback":
		state, err = client.RollbackSharedLAN(ctx, expected, request.ID)
	}
	result := state.Status
	if err != nil {
		result = "unconfirmed"
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, auditErr := s.db.Exec(auditCtx, "UPDATE audit_logs SET result=$2 WHERE id=$1", auditID, result); auditErr != nil {
		return state, errors.Join(err, ErrSharedLANAudit, auditErr)
	}
	if err == nil && (state.Status == "confirmed" || state.Status == "rolled_back") {
		s.refreshAfterOperation(context.WithoutCancel(ctx), user.OrganizationID, host)
	}
	return state, err
}
