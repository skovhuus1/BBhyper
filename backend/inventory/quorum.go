package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
)

type HostQuorum struct {
	cluster.QuorumObservation
	HostNames map[string]string `json:"hostNames,omitempty"`
}

func (s *Service) ChangeQuorumMembership(ctx context.Context, organizationID, host string, command agent.QuorumMembershipCommand) (agent.QuorumMembershipResult, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return agent.QuorumMembershipResult{}, err
	}
	defer client.Close()
	return client.ChangeQuorumMembership(ctx, expected, command)
}

func (s *Service) ProvisionQuorum(ctx context.Context, organizationID, host string, command cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return cluster.QuorumProvisionResult{}, err
	}
	defer client.Close()
	return client.ProvisionQuorum(ctx, expected, command)
}

func (s *Service) QuorumCertificates(ctx context.Context, organizationID, host string, request cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return cluster.QuorumCertificateRequests{}, err
	}
	defer client.Close()
	return client.QuorumCertificates(ctx, expected, request)
}

func (s *Service) QuorumObservation(ctx context.Context, organizationID, host string) (HostQuorum, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return HostQuorum{}, err
	}
	defer client.Close()
	observation, err := client.QuorumObservation(ctx, expected)
	if err != nil {
		return HostQuorum{}, err
	}
	result := HostQuorum{QuorumObservation: observation}
	ids := make([]string, 0, len(observation.Members))
	for _, member := range observation.Members {
		if agent.ValidID(member.Name) {
			ids = append(ids, member.Name)
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.Query(ctx, `SELECT agent_id::text,name FROM host_connections
		WHERE organization_id=$1 AND agent_id=ANY($2::uuid[])`, organizationID, ids)
	if err != nil {
		return HostQuorum{}, err
	}
	defer rows.Close()
	names := make(map[string]string, len(ids))
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return HostQuorum{}, err
		}
		names[id] = name
	}
	result.HostNames = make(map[string]string, len(names))
	for _, member := range observation.Members {
		if name := names[member.Name]; name != "" {
			result.HostNames[member.ID] = name
		}
	}
	return result, rows.Err()
}
