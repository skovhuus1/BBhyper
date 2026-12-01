package inventory

import (
	"context"

	"virtualization-platform/container-engine"
)

func (s *Service) ContainerJob(ctx context.Context, organizationID, hostID, id string, input container.JobInput) (container.JobStatus, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return container.JobStatus{}, err
	}
	defer client.Close()
	status, err := client.ContainerJob(ctx, expectedID, id, input)
	if err == nil && status.State == "completed" {
		s.refreshAfterOperation(ctx, organizationID, hostID)
	}
	return status, err
}
