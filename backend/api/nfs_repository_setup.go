package api

import (
	"errors"
	"net/http"
	"strings"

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
	writeMountedSetupResult(w, "nfs", result, err)
}

func (s *Server) registerNFSRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.NFSRegistrationRequest
	defer func() { input.RecoveryIdentity = "" }()
	if !decodeBody(w, r, &input, backup.NFSConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_nfs_registration", "Provide an NFS connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterNFSRepository(r.Context(), user.OrganizationID, host, input)
	writeMountedSetupResult(w, "nfs", result, err)
}

func writeMountedSetupResult(w http.ResponseWriter, protocol string, result backup.MountedRepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	prefix := "backup_" + protocol + "_"
	label := strings.ToUpper(protocol)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, prefix+"connection_unavailable", "This agent version does not support "+label+" setup.")
	case errors.As(err, &failure) && failure.Code == prefix+"capabilities":
		writeError(w, http.StatusConflict, failure.Code, "The "+label+" destination failed the durable publication or cleanup test.")
	case errors.As(err, &failure) && failure.Code == prefix+"connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not mount or verify the "+label+" destination.")
	case errors.As(err, &failure) && failure.Code == prefix+"registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the "+label+" destination with these connection and recovery details.")
	default:
		writeError(w, http.StatusServiceUnavailable, prefix+"connection_unavailable", "The selected host could not complete "+label+" setup.")
	}
}
