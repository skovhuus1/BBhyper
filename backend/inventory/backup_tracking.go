package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) VMBackupTracking(ctx context.Context, organization, host, vm string) (compute.BackupTrackingReport, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	defer client.Close()
	return client.VMBackupTracking(ctx, agentID, vm)
}
