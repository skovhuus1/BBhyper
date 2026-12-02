package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"virtualization-platform/backup-engine"
)

func (l Linux) BackupCatalog(ctx context.Context, _ string, query backup.CatalogQuery) (backup.Catalog, error) {
	result, err := backup.ReadManagedCatalog(ctx, query)
	switch {
	case errors.Is(err, backup.ErrManagedRepository):
		return result, VMError{"backup_repository_unavailable"}
	case errors.Is(err, os.ErrNotExist):
		return result, VMError{"backup_catalog_missing"}
	case errors.Is(err, backup.ErrIntegrity):
		return result, VMError{"backup_catalog_integrity"}
	default:
		return result, err
	}
}

func backupCatalogHandler(agentID string, read func(context.Context, string, backup.CatalogQuery) (backup.Catalog, error)) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_catalog", read,
		func(id string, input backup.CatalogQuery) bool { return id == agentID && input.Valid() }, 8*time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"backup_catalog_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) BackupCatalog(ctx context.Context, agentID string, query backup.CatalogQuery) (backup.Catalog, error) {
	var result backup.Catalog
	if !ValidID(agentID) || !query.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/backup-catalog/"+agentID, query, &result, 512*1024)
	if err == nil && !result.Valid(query) {
		return backup.Catalog{}, ErrProtocol
	}
	return result, err
}
