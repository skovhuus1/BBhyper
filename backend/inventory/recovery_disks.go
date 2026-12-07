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
