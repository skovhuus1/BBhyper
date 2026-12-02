package inventory

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrSSHAudit = errors.New("could not record SSH access change")

func (s *Service) SSHAccess(ctx context.Context, user auth.User, host string, command agent.SSHAccessCommand) (agent.SSHAccessState, error) {
	client, expected, err := s.connectAgent(ctx, s.db, user.OrganizationID, host)
	if err != nil {
		return agent.SSHAccessState{}, err
	}
	defer client.Close()
	if command.Enabled == nil {
		return client.SSHAccess(ctx, expected, command)
	}

	action := "host.ssh.disable"
	if *command.Enabled {
		action = "host.ssh.enable"
	}
	var auditID string
	if err := s.db.QueryRow(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'requested') RETURNING id::text`,
		user.OrganizationID, user.ID, host, action).Scan(&auditID); err != nil {
		return agent.SSHAccessState{}, errors.Join(ErrSSHAudit, err)
	}
	state, err := client.SSHAccess(ctx, expected, command)
	result := "confirmed"
	if err != nil {
		result = "unconfirmed"
		var failure agent.VMError
		if errors.As(err, &failure) && (failure.Code == "ssh_access_changed" || failure.Code == "ssh_access_unsupported") {
			result = "rejected"
		}
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, auditErr := s.db.Exec(auditCtx, "UPDATE audit_logs SET result=$2 WHERE id=$1", auditID, result); auditErr != nil {
		return state, errors.Join(ErrSSHAudit, auditErr)
	}
	return state, err
}
