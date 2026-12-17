package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

const backupReadPermission = "backups.read"

func (s *Server) getBackupHosts(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.inventory.BackupHosts(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read backup hosts", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) getBackupCatalog(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, backupReadPermission)
	if !ok {
		return
	}
	query := backup.CatalogQuery{RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point")}
	if query.RepositoryID != "" {
		query.Limit = 25
		if value := r.URL.Query().Get("offset"); value != "" {
			offset, err := strconv.Atoi(value)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_backup_catalog", "Provide a valid page offset.")
				return
			}
			query.Offset = offset
		}
	}
	if !query.Valid() || !agent.ValidID(r.PathValue("id")) {
		writeError(w, http.StatusBadRequest, "invalid_backup_catalog", "Provide valid backup catalog identifiers.")
		return
	}
	result, err := s.inventory.BackupCatalog(r.Context(), user.OrganizationID, r.PathValue("id"), query)
	var hostError *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.As(err, &hostError) && hostError.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_catalog_unsupported", "This agent version does not publish backup repositories.")
	case errors.As(err, &failure) && failure.Code == "backup_catalog_missing":
		writeError(w, http.StatusNotFound, failure.Code, "This repository or recovery point is no longer available.")
	case errors.As(err, &failure) && failure.Code == "backup_catalog_integrity":
		writeError(w, http.StatusConflict, failure.Code, "The recovery metadata could not be verified.")
	case errors.As(err, &failure) && failure.Code == "backup_repository_unavailable":
		writeError(w, http.StatusServiceUnavailable, failure.Code, "The registered backup repository is unavailable.")
	default:
		writeError(w, http.StatusBadGateway, "backup_catalog_unavailable", "The backup catalog could not be read from its host.")
	}
}
