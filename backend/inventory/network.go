package inventory

import (
	"context"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/network-engine"
)

func (s *Service) GuestUplinks(ctx context.Context, organizationID, hostID, id string) ([]network.UplinkObservation, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.GuestUplinks(ctx, expectedID, id)
}

func (s *Service) PlanGuestUplink(ctx context.Context, organizationID, hostID, id string, change network.UplinkChange) (network.UplinkPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return network.UplinkPlan{}, err
	}
	defer client.Close()
	return client.PlanGuestUplink(ctx, expectedID, id, change)
}

func (s *Service) ApplyGuestUplink(ctx context.Context, organizationID, hostID, id string, plan network.UplinkPlan) (network.UplinkPlan, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return network.UplinkPlan{}, err
	}
	defer client.Close()
	result, err := client.ApplyGuestUplink(ctx, expectedID, id, plan)
	if err == nil {
		s.refreshAfterOperation(ctx, organizationID, hostID)
	}
	return result, err
}

func (s *Service) PlanPortGroup(ctx context.Context, organizationID, hostID, id string, change agent.PortGroupChange) (agent.PortGroupPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.PortGroupPlan{}, err
	}
	defer client.Close()
	return client.PlanPortGroup(ctx, expectedID, id, change)
}

func (s *Service) ApplyPortGroup(ctx context.Context, organizationID, hostID, id string, plan agent.PortGroupPlan) (agent.PortGroupPlan, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.PortGroupPlan{}, err
	}
	defer client.Close()
	result, err := client.ApplyPortGroup(ctx, expectedID, id, plan)
	if err == nil {
		s.refreshAfterOperation(ctx, organizationID, hostID)
	}
	return result, err
}
