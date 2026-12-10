package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) ReplicateLocalDisk(ctx context.Context, organization, host, id string, input compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.LocalReplicationStatus{}, err
	}
	defer client.Close()
	return client.ReplicateLocalDisk(ctx, expected, id, input)
}
