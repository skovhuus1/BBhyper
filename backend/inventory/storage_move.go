package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) MoveVMStorage(ctx context.Context, organization, host, id string, input compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.StorageMoveStatus{}, err
	}
	defer client.Close()
	return client.MoveVMStorage(ctx, expected, id, input)
}
