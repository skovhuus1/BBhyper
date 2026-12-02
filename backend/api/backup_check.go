package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupCheckHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupCheckHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"))
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_check", "Provide valid backup check identifiers.")
	case err != nil:
		s.internalError(w, "read backup check history", err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupCheck(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckBackupPermission)
	if !ok {
		return
	}
	var body struct {
		ID             string   `json:"id"`
		ManifestSHA256 string   `json:"manifestSha256"`
		TimeoutSeconds uint16   `json:"timeoutSeconds"`
		Application    string   `json:"application,omitempty"`
		Arguments      []string `json:"arguments,omitempty"`
	}
	if !decodeBody(w, r, &body, 24*1024) {
		return
	}
	input := backup.RestoreCheckRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: body.ManifestSHA256,
	}, TimeoutSeconds: body.TimeoutSeconds, Application: body.Application, Arguments: body.Arguments}
	job, err := s.jobs.SubmitBackupCheck(r.Context(), user, r.PathValue("id"), body.ID, input)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_check", "Provide a recovery point, manifest digest and valid test options.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_check_unavailable", "This host cannot run isolated backup checks.")
	case errors.Is(err, jobs.ErrBackupCheckBusy):
		writeError(w, http.StatusConflict, "backup_check_busy", "This host already has an active backup check.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_check_conflict", "This backup check identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue isolated backup check", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
