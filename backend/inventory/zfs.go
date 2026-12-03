package inventory

import (
	"context"

	"virtualization-platform/storage-engine"
)

func (s *Service) ReadZFSDatasets(ctx context.Context, organizationID, hostID, poolGUID string) (storage.ZFSDatasetInventory, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.ZFSDatasetInventory{}, err
	}
	defer client.Close()
	return client.ReadZFSDatasets(ctx, agentID, poolGUID)
}

func (s *Service) ChangeZFSDataset(ctx context.Context, organizationID, hostID, id string, input storage.ZFSChange) (storage.ZFSChangeResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.ZFSChangeResult{}, err
	}
	defer client.Close()
	return client.ChangeZFSDataset(ctx, agentID, id, input)
}
