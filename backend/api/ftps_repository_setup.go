package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testFTPSConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.FTPSConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.FTPSConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_ftps_connection", "Provide a valid FTPS server, directory and credentials.")
		return
	}
	result, err := s.inventory.TestFTPSConnection(r.Context(), user.OrganizationID, host, input)
	writeFTPSSetupResult(w, result, err)
}

func (s *Server) registerFTPSRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.FTPSRegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.FTPSConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_ftps_registration", "Provide an FTPS connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterFTPSRepository(r.Context(), user.OrganizationID, host, input)
	writeFTPSSetupResult(w, result, err)
}

func writeFTPSSetupResult(w http.ResponseWriter, result backup.FTPSRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_ftps_connection_unavailable", "This agent version does not support FTPS setup.")
	case errors.As(err, &failure) && failure.Code == "backup_ftps_capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The FTPS server must support verified writes, rename without overwrite and cleanup.")
	case errors.As(err, &failure) && failure.Code == "backup_ftps_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the FTPS connection or directory.")
	case errors.As(err, &failure) && failure.Code == "backup_ftps_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the FTPS repository with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_ftps_connection_unavailable", "The selected host could not complete FTPS setup.")
	}
}
