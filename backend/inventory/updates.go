package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
	"virtualization-platform/update-engine"
)

func (s *Service) DeliverUpdate(ctx context.Context, organizationID, hostID string, delivery *update.Delivery) (update.StagedUpdate, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	defer client.Close()
	return client.DeliverUpdate(ctx, expectedID, delivery)
}

func (s *Service) PlanUpdate(ctx context.Context, organizationID, hostID, manifestID string, input agent.UpdatePlanRequest) (update.NodePreview, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.NodePreview{}, err
	}
	defer client.Close()
	return client.PlanUpdate(ctx, expectedID, manifestID, input)
}
