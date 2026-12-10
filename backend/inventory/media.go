package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (s *Service) BrowseISO(ctx context.Context, organizationID, hostID string, request compute.ISOLibraryRequest) (compute.ISOLibraryResult, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return compute.ISOLibraryResult{}, err
	}
	defer client.Close()
	result, err := client.BrowseISO(ctx, agentID, request)
	if err != nil {
		return compute.ISOLibraryResult{}, err
	}
	return s.visibleISOs(ctx, organizationID, hostID, result)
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
	if err := jobs.CheckExternalISOVisible(ctx, s.db, organizationID, sourceID, source); err != nil {
		return compute.ExternalISO{}, err
	}
	verified, err := provider.VerifyISOShare(ctx, sourceAgent, compute.ISOShareRequest{Source: source})
	if err != nil {
		return compute.ExternalISO{}, err
	}
	result, err := destination.VerifyISOShare(ctx, destinationAgent, compute.ISOShareRequest{Match: verified.Fingerprint})
	var failure agent.VMError
	if errors.As(err, &failure) && (failure.Code == "vm_iso_missing" || failure.Code == "iso_store_unavailable" || failure.Code == "vm_iso_format") {
		return compute.ExternalISO{}, agent.VMError{Code: "iso_share_unavailable"}
	}
	if err != nil {
		return compute.ExternalISO{}, err
	}
	if err := jobs.CheckExternalISOVisible(ctx, s.db, organizationID, destinationID, result.File); err != nil {
		return compute.ExternalISO{}, err
	}
	return result.File, nil
}

func (s *Service) CopyPeerISO(ctx context.Context, organizationID, destinationID, id, name string, source agent.PeerISOSource,
	reserve func(string, int64) error, report func(media.Progress) error,
) (media.Result, error) {
	destination, destinationAgent, err := s.connectAgent(ctx, s.db, organizationID, destinationID)
	if err != nil {
		return media.Result{}, err
	}
	defer destination.Close()
	provider, sourceAgent, err := s.connectAgent(ctx, s.db, organizationID, source.HostID)
	if err != nil {
		return media.Result{}, err
	}
	defer provider.Close()
	if sourceAgent == destinationAgent {
		return media.Result{}, agent.VMError{Code: "invalid_iso"}
	}
	identity, err := destination.ISODestinationIdentity(ctx, destinationAgent, id)
	if err != nil {
		return media.Result{}, err
	}
	offer, err := provider.OfferISO(ctx, sourceAgent, id, agent.ISOOfferRequest{Source: source.File, Destination: identity.SHA256})
	if err != nil {
		return media.Result{}, err
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		_ = provider.RevokeISO(release, sourceAgent, id, offer.Token)
	}()
	if err := reserve(offer.SHA256, offer.Bytes); err != nil {
		return media.Result{}, err
	}
	input := provider.ISOPeerPullFrom(name, offer)
	input.StorageID = source.DestinationStorageID
	return destination.PullISO(ctx, destinationAgent, id, input, report)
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

func (s *Service) DeleteISO(ctx context.Context, tx pgx.Tx, organizationID, hostID string, ref compute.ExternalISO) (agent.ISODeleteResult, error) {
	client, agentID, err := s.connectAgent(ctx, tx, organizationID, hostID)
	if err != nil {
		return agent.ISODeleteResult{}, err
	}
	defer client.Close()
	return client.DeleteISO(ctx, agentID, ref)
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
	return s.AppendISOUploadAt(ctx, owner, hostID, uploadID, "", offset, chunk)
}

func (s *Service) AppendISOUploadAt(ctx context.Context, owner media.UploadOwner, hostID, uploadID, storageID string, offset int64, chunk []byte) (media.UploadStatus, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, owner.Organization, hostID)
	if err != nil {
		return media.UploadStatus{}, err
	}
	defer client.Close()
	return client.AppendISOUploadAt(ctx, agentID, uploadID, owner, storageID, offset, chunk)
}
