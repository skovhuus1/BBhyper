package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testRsyncConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.RsyncConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.RsyncConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.ValidTest() {
		writeError(w, http.StatusBadRequest, "invalid_backup_rsync_connection", "Provide a valid SSH server, directory, credentials and host-key fingerprint.")
		return
	}
	result, err := s.inventory.TestRsyncConnection(r.Context(), user.OrganizationID, host, input)
	writeRsyncSetupResult(w, result, err)
}

func (s *Server) registerRsyncRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.RsyncRegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.RsyncConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_rsync_registration", "Provide a Rsync connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterRsyncRepository(r.Context(), user.OrganizationID, host, input)
	writeRsyncSetupResult(w, result, err)
}

func writeRsyncSetupResult(w http.ResponseWriter, result backup.RsyncRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_rsync_connection_unavailable", "This agent version does not support Rsync setup.")
	case errors.As(err, &failure) && failure.Code == "backup_rsync_host_key":
		writeError(w, http.StatusConflict, failure.Code, "The SSH server fingerprint does not match the approved fingerprint.")
	case errors.As(err, &failure) && failure.Code == "backup_rsync_capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The Rsync server must support verified writes, atomic publication without overwrite and cleanup.")
	case errors.As(err, &failure) && failure.Code == "backup_rsync_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the Rsync connection or directory.")
	case errors.As(err, &failure) && failure.Code == "backup_rsync_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the Rsync repository with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_rsync_connection_unavailable", "The selected host could not complete Rsync setup.")
	}
}
