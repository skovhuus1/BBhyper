package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupCopyHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupCopyHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"))
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_copy", "Provide valid backup copy identifiers.")
	case err != nil:
		s.internalError(w, "read backup copy history", err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupCopy(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CopyBackupPermission)
	if !ok {
		return
	}
	var body struct {
		ID                      string `json:"id"`
		ManifestSHA256          string `json:"manifestSha256"`
		DestinationRepositoryID string `json:"destinationRepositoryId"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	input := backup.CopyRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: body.ManifestSHA256,
	}, DestinationRepositoryID: body.DestinationRepositoryID}
	job, err := s.jobs.SubmitBackupCopy(r.Context(), user, r.PathValue("id"), body.ID, input)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_copy", "Provide a recovery point, manifest digest and a different backup repository.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_copy_unavailable", "This host cannot copy backups.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_copy_conflict", "This copy job identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue backup copy", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
