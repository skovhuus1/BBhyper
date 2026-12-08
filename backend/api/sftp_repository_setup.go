package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testSFTPConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.SFTPConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.SFTPConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.ValidTest() {
		writeError(w, http.StatusBadRequest, "invalid_backup_sftp_connection", "Provide a valid SFTP host, path, host fingerprint and credentials.")
		return
	}
	result, err := s.inventory.TestSFTPConnection(r.Context(), user.OrganizationID, host, input)
	writeSFTPSetupResult(w, result, err)
}

func (s *Server) registerSFTPRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.SFTPRegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.SFTPConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_sftp_registration", "Provide an SFTP connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterSFTPRepository(r.Context(), user.OrganizationID, host, input)
	writeSFTPSetupResult(w, result, err)
}

func writeSFTPSetupResult(w http.ResponseWriter, result backup.SFTPRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_sftp_connection_unavailable", "This agent version does not support SFTP setup.")
	case errors.As(err, &failure) && failure.Code == "backup_sftp_host_key":
		writeError(w, http.StatusConflict, failure.Code, "The SFTP server host key does not match the supplied fingerprint.")
	case errors.As(err, &failure) && failure.Code == "backup_sftp_capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The SFTP server must support hardlink and fsync extensions.")
	case errors.As(err, &failure) && failure.Code == "backup_sftp_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the SFTP connection or repository directory.")
	case errors.As(err, &failure) && failure.Code == "backup_sftp_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the SFTP repository with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_sftp_connection_unavailable", "The selected host could not complete SFTP setup.")
	}
}
