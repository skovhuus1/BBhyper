package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) ReadRecoveryDisks(ctx context.Context, organizationID, hostID string) (compute.RecoveryDiskInventory, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return compute.RecoveryDiskInventory{}, err
	}
	defer client.Close()
	return client.ReadRecoveryDisks(ctx, agentID)
}

func (s *Service) InspectRecoveryDisk(ctx context.Context, organizationID, hostID string,
	source compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return compute.RecoveryDiskAnalysis{}, err
	}
	defer client.Close()
	return client.InspectRecoveryDisk(ctx, agentID, source)
}

func (s *Service) BrowseRecoveryDisk(ctx context.Context, organizationID, hostID string,
	query compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return compute.RecoveryDiskFilePage{}, err
	}
	defer client.Close()
	return client.BrowseRecoveryDisk(ctx, agentID, query)
}
