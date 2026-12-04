package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) listLocalBackupStorage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_backup_local_storage", "Provide a valid backup host.")
		return
	}
	result, err := s.inventory.ListLocalBackupStorage(r.Context(), user.OrganizationID, host)
	writeLocalRepositoryResult(w, result, err)
}

func (s *Server) testLocalRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.LocalRepositoryRequest
	if !decodeBody(w, r, &input, backup.LocalRepositoryRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_local_connection", "Provide a valid storage, relative backup directory and capacity limit.")
		return
	}
	result, err := s.inventory.TestLocalRepository(r.Context(), user.OrganizationID, host, input)
	writeLocalRepositoryResult(w, result, err)
}

func (s *Server) registerLocalRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.LocalRepositoryRegistration
	if !decodeBody(w, r, &input, backup.LocalRepositoryRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_local_registration", "Provide a local backup storage, directory and repository name.")
		return
	}
	result, err := s.inventory.RegisterLocalRepository(r.Context(), user.OrganizationID, host, input)
	writeLocalRepositoryResult(w, result, err)
}

func writeLocalRepositoryResult(w http.ResponseWriter, result any, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_local_storage_unavailable", "This agent version does not support local backup setup.")
	case errors.As(err, &failure) && failure.Code == "backup_repository_capacity":
		writeError(w, http.StatusConflict, failure.Code, "The selected storage or repository cannot satisfy the capacity limit.")
	case errors.As(err, &failure) && failure.Code == "backup_local_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the selected local backup directory.")
	case errors.As(err, &failure) && failure.Code == "backup_local_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the selected local backup directory.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_local_storage_unavailable", "The selected host could not provide local backup storage.")
	}
}
