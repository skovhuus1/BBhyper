package inventory

import (
	"context"

	"virtualization-platform/backend/media"
)

func (s *Service) DownloadISO(ctx context.Context, organizationID, hostID, id string, request media.Request,
	report func(media.Progress) error) (media.Result, error) {
	client, expectedID, err := s.connectAgent(ctx, organizationID, hostID)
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
