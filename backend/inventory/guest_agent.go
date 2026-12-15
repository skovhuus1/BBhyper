package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) VMGuestAgent(ctx context.Context, organization, host, vm string) (compute.GuestAgentReport, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.GuestAgentReport{}, err
	}
	defer client.Close()
	return client.VMGuestAgent(ctx, agentID, vm)
}

func (s *Service) Docker(ctx context.Context, organization, host, vm string, r compute.DockerRequest) (compute.DockerResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.DockerResult{}, err
	}
	defer client.Close()
	return client.Docker(ctx, agentID, vm, r)
}
