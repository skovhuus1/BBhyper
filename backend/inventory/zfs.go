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
