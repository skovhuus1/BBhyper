package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
	"virtualization-platform/storage-engine"
)

func (s *Service) ListLocalDatastores(ctx context.Context, organizationID, hostID string) (storage.LocalDatastoreInventory, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.LocalDatastoreInventory{}, err
	}
	defer client.Close()
	return client.ListLocalDatastores(ctx, agentID)
}

func (s *Service) ChangeLocalDatastore(ctx context.Context, organizationID, hostID, id string, change storage.LocalDatastoreChange) (agent.LocalDatastoreResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.LocalDatastoreResult{}, err
	}
	defer client.Close()
	return client.ChangeLocalDatastore(ctx, agentID, id, change)
}
