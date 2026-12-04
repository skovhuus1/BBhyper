package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testWebDAVConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.WebDAVConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.WebDAVConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_webdav_connection", "Provide a valid HTTPS WebDAV collection and credentials.")
		return
	}
	result, err := s.inventory.TestWebDAVConnection(r.Context(), user.OrganizationID, host, input)
	writeWebDAVSetupResult(w, result, err)
}

func (s *Server) registerWebDAVRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.WebDAVRegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.WebDAVConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_webdav_registration", "Provide a WebDAV connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterWebDAVRepository(r.Context(), user.OrganizationID, host, input)
	writeWebDAVSetupResult(w, result, err)
}

func writeWebDAVSetupResult(w http.ResponseWriter, result backup.WebDAVRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_webdav_connection_unavailable", "This agent version does not support WebDAV setup.")
	case errors.As(err, &failure) && failure.Code == "backup_webdav_capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The WebDAV server must support verified writes, MOVE without overwrite and cleanup.")
	case errors.As(err, &failure) && failure.Code == "backup_webdav_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the WebDAV connection or collection.")
	case errors.As(err, &failure) && failure.Code == "backup_webdav_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the WebDAV collection with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_webdav_connection_unavailable", "The selected host could not complete WebDAV setup.")
	}
}
