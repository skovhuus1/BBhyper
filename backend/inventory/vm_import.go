package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func (s *Service) PreviewDiskImport(ctx context.Context, actor auth.User, host string, query agent.DiskImportQuery) (compute.DiskImportSource, error) {
	client, id, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return compute.DiskImportSource{}, err
	}
	defer client.Close()
	return client.PreviewDiskImport(ctx, id, query)
}

func (s *Service) ImportVM(ctx context.Context, organization, host, id string, spec compute.VMImportSpec) (compute.VMImportStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.VMImportStatus{}, err
	}
	defer client.Close()
	result, err := client.ImportVM(ctx, expected, id, spec)
	if err == nil && result.State == "completed" {
		s.refreshAfterOperation(ctx, organization, host)
	}
	return result, err
}
