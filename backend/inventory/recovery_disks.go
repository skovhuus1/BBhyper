package inventory

import (
	"context"
	"net/http"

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

func (s *Service) PrepareRecoveryDownload(ctx context.Context, organization, host string,
	input compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.RecoveryDownload{}, err
	}
	defer client.Close()
	return client.PrepareRecoveryDownload(ctx, agentID, input)
}

func (s *Service) RecoveryDownload(r *http.Request, organization, host string, download compute.RecoveryDownload) (*http.Response, error) {
	client, agentID, err := s.connectAgent(r.Context(), s.db, organization, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.RecoveryDownload(r, agentID, download)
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

func (s *Service) BackupMount(ctx context.Context, organization, host string,
	operation compute.BackupMountOperation) (compute.BackupMountStatus, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.BackupMountStatus{}, err
	}
	defer client.Close()
	return client.BackupMount(ctx, agentID, operation)
}
