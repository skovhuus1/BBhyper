package inventory

import (
	"context"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (s *Service) BrowseISO(ctx context.Context, organizationID, hostID string, request compute.ISOLibraryRequest) (compute.ISOLibraryResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return compute.ISOLibraryResult{}, err
	}
	defer client.Close()
	return client.BrowseISO(ctx, agentID, request)
}

func (s *Service) ResolveSharedISO(ctx context.Context, organizationID, destinationID, sourceID string, source compute.ExternalISO) (compute.ExternalISO, error) {
	destination, destinationAgent, err := s.connectAgent(ctx, s.db, organizationID, destinationID)
	if err != nil {
		return compute.ExternalISO{}, err
	}
	defer destination.Close()
	provider, sourceAgent, err := s.connectAgent(ctx, s.db, organizationID, sourceID)
	if err != nil {
		return compute.ExternalISO{}, err
	}
	defer provider.Close()
	verified, err := provider.VerifyISOShare(ctx, sourceAgent, compute.ISOShareRequest{Source: source})
	if err != nil {
		return compute.ExternalISO{}, err
	}
	result, err := destination.VerifyISOShare(ctx, destinationAgent, compute.ISOShareRequest{Match: verified.Fingerprint})
	return result.File, err
}

func (s *Service) DownloadISO(ctx context.Context, organizationID, hostID, id string, request media.Request,
	report func(media.Progress) error) (media.Result, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return media.Result{}, err
	}
	defer client.Close()
	result, err := client.DownloadISO(ctx, expectedID, id, request, report)
	if err != nil {
		return media.Result{}, err
	}
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, nil
}

func (s *Service) CleanupISO(ctx context.Context, tx pgx.Tx, organizationID, hostID, vmID string, ref media.CacheReference) (media.CacheDisposition, error) {
	client, expectedID, err := s.connectAgent(ctx, tx, organizationID, hostID)
	if err != nil {
		return "", err
	}
	defer client.Close()
	return client.CleanupISO(ctx, expectedID, vmID, ref)
}

func (s *Service) ManageISOUpload(ctx context.Context, owner media.UploadOwner, hostID, uploadID string, input media.UploadRequest) (media.UploadStatus, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, owner.Organization, hostID)
	if err != nil {
		return media.UploadStatus{}, err
	}
	defer client.Close()
	status, err := client.ManageISOUpload(ctx, agentID, uploadID, owner, input)
	if err == nil && status.Result != nil && input.Action == "finish" {
		s.refreshAfterOperation(ctx, owner.Organization, hostID)
	}
	return status, err
}

func (s *Service) AppendISOUpload(ctx context.Context, owner media.UploadOwner, hostID, uploadID string, offset int64, chunk []byte) (media.UploadStatus, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, owner.Organization, hostID)
	if err != nil {
		return media.UploadStatus{}, err
	}
	defer client.Close()
	return client.AppendISOUpload(ctx, agentID, uploadID, owner, offset, chunk)
}
