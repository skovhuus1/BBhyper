package inventory

import (
	"context"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/network-engine"
)

func (s *Service) PlanPortGroup(ctx context.Context, organizationID, hostID, id string, group network.PortGroup) (agent.PortGroupPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.PortGroupPlan{}, err
	}
	defer client.Close()
	return client.PlanPortGroup(ctx, expectedID, id, group)
}

func (s *Service) CreatePortGroup(ctx context.Context, organizationID, hostID, id string, plan agent.PortGroupPlan) (agent.PortGroupPlan, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.PortGroupPlan{}, err
	}
	defer client.Close()
	result, err := client.CreatePortGroup(ctx, expectedID, id, plan)
	if err == nil {
		s.refreshAfterOperation(ctx, organizationID, hostID)
	}
	return result, err
}
