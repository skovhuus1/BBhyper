package inventory

import (
	"context"
	"net/http"

	"virtualization-platform/compute-engine"
)

func (s *Service) ExportVM(ctx context.Context, organization, host, id string, spec compute.VMExportSpec) (compute.VMExportStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.VMExportStatus{}, err
	}
	defer client.Close()
	return client.ExportVM(ctx, expected, id, spec)
}

func (s *Service) VMExportDownload(r *http.Request, organization, host, id string, artifact compute.VMExportArtifact) (*http.Response, error) {
	client, expected, err := s.connectAgent(r.Context(), s.db, organization, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.VMExportDownload(r, expected, id, artifact)
}
