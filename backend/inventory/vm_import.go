package inventory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func (s *Service) PreviewDiskImport(ctx context.Context, actor auth.User, host string, query agent.DiskImportQuery) (compute.DiskImportSource, error) {
	client, id, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return compute.DiskImportSource{}, err
	}
	defer client.Close()
	return client.PreviewDiskImport(ctx, id, query)
}

func (s *Service) ImportVM(ctx context.Context, organization, host, id string, spec compute.VMImportSpec) (compute.VMImportStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.VMImportStatus{}, err
	}
	defer client.Close()
	result, err := client.ImportVM(ctx, expected, id, spec)
	var failure agent.VMError
	if spec.Source.Export.HostID != "" && errors.As(err, &failure) && failure.Code == agent.VMImportTransferRequired {
		result, err = s.transferVMImportArchive(ctx, organization, client, expected, id, spec.Source.Export)
	}
	if err == nil && result.State == "completed" {
		s.refreshAfterOperation(ctx, organization, host)
	}
	return result, err
}

func (s *Service) transferVMImportArchive(ctx context.Context, organization string, destination *agent.Client,
	destinationID, id string, export compute.VMImportExport,
) (compute.VMImportStatus, error) {
	offset, err := destination.VMImportArchiveOffset(ctx, destinationID, id, export.Artifact.Bytes)
	if err != nil {
		return compute.VMImportStatus{}, err
	}
	source, sourceID, err := s.connectAgent(ctx, s.db, organization, export.HostID)
	if err != nil {
		return compute.VMImportStatus{}, err
	}
	defer source.Close()
	work, cancel := context.WithTimeout(ctx, 34*time.Second)
	defer cancel()
	start := offset
	for offset < export.Artifact.Bytes {
		length := min(compute.VMImportChunkBytes, export.Artifact.Bytes-offset)
		err := relayVMImportChunk(work, source, sourceID, destination, destinationID, id, export, offset, length)
		if err != nil {
			var failure agent.VMError
			if (work.Err() != nil && ctx.Err() == nil && offset > start) ||
				(errors.As(err, &failure) && failure.Code == agent.VMImportTransferRequired) {
				break
			}
			return compute.VMImportStatus{}, err
		}
		offset += length
	}
	return compute.VMImportStatus{State: "transferring"}, nil
}

func relayVMImportChunk(ctx context.Context, source *agent.Client, sourceID string, destination *agent.Client,
	destinationID, id string, export compute.VMImportExport, offset, length int64,
) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "/export.ova", nil)
	if err != nil {
		return err
	}
	end := offset + length - 1
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end))
	response, err := source.VMExportDownload(request, sourceID, export.ID, export.Artifact)
	if err != nil {
		var unavailable *agent.HTTPError
		if errors.As(err, &unavailable) && unavailable.Status == http.StatusNotFound {
			return agent.VMError{Code: "vm_import_origin_unavailable"}
		}
		return err
	}
	defer response.Body.Close()
	span := fmt.Sprintf("bytes %d-%d/%d", offset, end, export.Artifact.Bytes)
	if response.StatusCode != http.StatusPartialContent || response.Header.Get("Content-Range") != span ||
		response.ContentLength != length {
		return agent.ErrProtocol
	}
	return destination.AppendVMImportArchive(ctx, destinationID, id, offset, length, response.Body)
}

func (s *Service) WriteDiskUpload(ctx context.Context, actor auth.User, host, key, format string, offset int64, data []byte, action string) error {
	client, id, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.WriteDiskUpload(ctx, id, key, format, offset, data, action)
}
