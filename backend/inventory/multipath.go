package inventory

import (
	"context"

	"virtualization-platform/storage-engine"
)

func (s *Service) ChangeMultipathPath(ctx context.Context, organization, host, id string, input storage.MultipathPathChange) (storage.MultipathPathResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return storage.MultipathPathResult{}, err
	}
	defer client.Close()
	return client.ChangeMultipathPath(ctx, agentID, id, input)
}
