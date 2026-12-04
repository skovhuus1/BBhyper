package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

const backupRepositoryManagePermission = "backups.repositories.manage"

func (s *Server) testS3Connection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.S3ConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.S3ConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_s3_connection", "Provide a valid HTTPS S3 endpoint, bucket and credentials.")
		return
	}
	result, err := s.inventory.TestS3Connection(r.Context(), user.OrganizationID, host, input)
	writeS3SetupResult(w, result, err)
}

func (s *Server) registerS3Repository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.S3RegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.S3ConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_s3_registration", "Provide a repository name, S3 connection details and a recovery identity.")
		return
	}
	result, err := s.inventory.RegisterS3Repository(r.Context(), user.OrganizationID, host, input)
	writeS3SetupResult(w, result, err)
}

func writeS3SetupResult(w http.ResponseWriter, result backup.S3RepositoryCheck, err error) {
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_s3_connection_unavailable", "This agent version does not support S3 setup.")
	case errors.As(err, &failure) && failure.Code == "backup_s3_connection_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not verify the S3 connection, credentials or repository namespace.")
	case errors.As(err, &failure) && failure.Code == "backup_s3_registration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The host could not register the S3 repository with these connection and recovery details.")
	case errors.As(err, &failure) && failure.Code == "backup_s3_object_lock":
		writeError(w, http.StatusConflict, failure.Code, "The host could not confirm S3 Object Lock on the selected bucket.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_s3_connection_unavailable", "The selected host could not complete S3 setup.")
	}
}
