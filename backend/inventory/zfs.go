package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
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

func (s *Service) ReadZFSScrub(ctx context.Context, organizationID, hostID, guid string) (storage.ZFSScrubStatus, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.ZFSScrubStatus{}, err
	}
	defer client.Close()
	return client.ReadZFSScrub(ctx, agentID, guid)
}

func (s *Service) ScrubZFS(ctx context.Context, organizationID, hostID, id, guid string) (agent.ZFSScrubRun, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.ZFSScrubRun{}, err
	}
	defer client.Close()
	return client.ScrubZFS(ctx, agentID, id, guid)
}

func (s *Service) ReadZFSPoolCandidates(ctx context.Context, organizationID, hostID string) (storage.ZFSPoolCandidates, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.ZFSPoolCandidates{}, err
	}
	defer client.Close()
	return client.ReadZFSPoolCandidates(ctx, agentID)
}

func (s *Service) CreateZFSPool(ctx context.Context, organizationID, hostID, id string, plan storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return storage.ZFSPoolCreated{}, err
	}
	defer client.Close()
	return client.CreateZFSPool(ctx, agentID, id, plan)
}
