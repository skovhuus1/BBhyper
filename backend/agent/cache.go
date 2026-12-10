package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (c *Client) CleanupISO(ctx context.Context, agentID, vmID string, ref media.CacheReference) (media.CacheDisposition, error) {
	if !ValidID(agentID) || !ValidID(vmID) || !ref.Valid() {
		return "", VMError{"invalid_iso"}
	}
	var result media.CacheDisposition
	if err := c.jsonOperation(ctx, agentID, "/v1/vms/"+vmID+"/cleanup-iso", ref, &result); err != nil {
		return "", err
	}
	switch result {
	case media.CacheRemoved, media.CacheAbsent, media.CacheInUse, media.CacheRetained:
		return result, nil
	default:
		return "", ErrProtocol
	}
}

func cleanupISO(ctx context.Context, vmID string, ref media.CacheReference, definitions string, importer *media.Downloader) (media.CacheDisposition, error) {
	result, err := importer.CleanupCache(ctx, ref, func() (media.CacheDisposition, error) {
		machines, err := compute.List(definitions)
		if err != nil {
			return "", err
		}
		disposition := cacheReferences(machines, vmID, ref)
		if disposition != media.CacheRetained {
			return disposition, nil
		}
		record, err := loadDeletedVM(definitions, vmID)
		if errors.Is(err, os.ErrNotExist) {
			return disposition, nil
		}
		if err != nil {
			return "", err
		}
		if archived := record.temporaryISO(); record.Completed && archived != nil && *archived == ref {
			return "", nil
		}
		return disposition, nil
	})
	var failure media.Error
	if errors.As(err, &failure) {
		return "", VMError{failure.Code}
	}
	return result, err
}

func cacheReferences(machines []compute.Definition, vmID string, ref media.CacheReference) media.CacheDisposition {
	confirmed := false
	for _, machine := range machines {
		if machine.ISOTemporary && machine.ISOSHA256 == ref.SHA256 && machine.ISOStorageID == ref.StorageID {
			return media.CacheInUse
		}
		if machine.ID == vmID && machine.FinishedInstallation.Temporary &&
			machine.FinishedInstallation.SHA256 == ref.SHA256 && machine.FinishedInstallation.StorageID == ref.StorageID &&
			machine.FinishedCacheID == ref.ID {
			confirmed = true
		}
	}
	if !confirmed {
		return media.CacheRetained
	}
	return ""
}
