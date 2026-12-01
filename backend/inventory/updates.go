package inventory

import (
	"context"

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
