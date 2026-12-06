package inventory

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrManagementGatewayAudit = errors.New("could not record the management gateway change")

func (s *Service) ManagementGateway(ctx context.Context, user auth.User, host string, command agent.ManagementGatewayCommand) (agent.ManagementGatewayState, error) {
	client, expected, err := s.connectAgent(ctx, s.db, user.OrganizationID, host)
	if err != nil {
		return agent.ManagementGatewayState{}, err
	}
	defer client.Close()
	if command.Action == "status" || command.Action == "preview" {
		return client.ManagementGateway(ctx, expected, command)
	}

	var auditID string
	if err := s.db.QueryRow(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'requested') RETURNING id::text`,
		user.OrganizationID, user.ID, host, "host.gateway."+command.Action).Scan(&auditID); err != nil {
		return agent.ManagementGatewayState{}, errors.Join(ErrManagementGatewayAudit, err)
	}
	state, err := client.ManagementGateway(ctx, expected, command)
	result := state.Status
	if err != nil {
		result = "unconfirmed"
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, auditErr := s.db.Exec(auditCtx, "UPDATE audit_logs SET result=$2 WHERE id=$1", auditID, result); auditErr != nil {
		return state, errors.Join(err, ErrManagementGatewayAudit, auditErr)
	}
	return state, err
}
