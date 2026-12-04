package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testNFSConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.NFSConnectionRequest
	if !decodeBody(w, r, &input, backup.NFSConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_nfs_connection", "Provide a valid NFS server, export, version and security mode.")
		return
	}
	result, err := s.inventory.TestNFSConnection(r.Context(), user.OrganizationID, host, input)
	writeNFSSetupResult(w, result, err)
}

func (s *Server) registerNFSRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.NFSRegistrationRequest
	if !decodeBody(w, r, &input, backup.NFSConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_nfs_registration", "Provide an NFS connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterNFSRepository(r.Context(), user.OrganizationID, host, input)
	writeNFSSetupResult(w, result, err)
}

func writeNFSSetupResult(w http.ResponseWriter, result backup.NFSRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_nfs_connection_unavailable", "This agent version does not support NFS setup.")
	case errors.As(err, &failure) && failure.Code == "backup_nfs_capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The NFS export failed the durable publication or cleanup test.")
	case errors.As(err, &failure) && failure.Code == "backup_nfs_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not mount or verify the NFS export.")
	case errors.As(err, &failure) && failure.Code == "backup_nfs_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the NFS export with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_nfs_connection_unavailable", "The selected host could not complete NFS setup.")
	}
}
