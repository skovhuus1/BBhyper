package inventory

import (
	"context"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/network-engine"
)

func (s *Service) PlanVXLAN(ctx context.Context, organizationID, hostID, id string, change agent.VXLANChange) (network.VXLANPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return network.VXLANPreview{}, err
	}
	defer client.Close()
	return client.PlanVXLAN(ctx, expectedID, id, change)
}

func (s *Service) ApplyVXLAN(ctx context.Context, organizationID, hostID, id string, plan network.VXLANPlan) error {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.ApplyVXLAN(ctx, expectedID, id, plan)
}
