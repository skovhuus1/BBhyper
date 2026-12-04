package inventory

import (
	"context"

	"virtualization-platform/compute-engine"
)

func (s *Service) FilesystemSnapshot(ctx context.Context, organization, host, job string, input compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.FilesystemSnapshotStatus{}, err
	}
	defer client.Close()
	return client.FilesystemSnapshot(ctx, expected, job, input)
}
