package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupVerificationHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	source := r.URL.Query().Get("offsite")
	if source != "" && source != "false" && source != "true" {
		writeError(w, http.StatusBadRequest, "invalid_backup_verification", "Provide a valid backup verification source.")
		return
	}
	result, err := s.jobs.BackupVerificationHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"), source == "true")
	if errors.Is(err, jobs.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "invalid_backup_verification", "Provide valid backup verification identifiers.")
	} else if err != nil {
		s.internalError(w, "read backup verification history", err)
	} else {
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupVerification(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.VerifyBackupPermission)
	if !ok {
		return
	}
	var input struct {
		ID             string `json:"id"`
		ManifestSHA256 string `json:"manifestSha256"`
		Offsite        bool   `json:"offsite,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	var unavailable agent.VMError
	job, err := s.jobs.SubmitBackupVerification(r.Context(), user, r.PathValue("id"), input.ID, backup.VerificationRequest{
		RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: input.ManifestSHA256, Offsite: input.Offsite,
	})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_verification", "Provide a valid recovery point and manifest digest.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_verify_conflict", "This verification identifier is already in use.")
	case errors.As(err, &unavailable) && unavailable.Code == "backup_verify_unavailable":
		writeError(w, http.StatusConflict, unavailable.Code, "The host cannot verify off-site backups.")
	case err != nil:
		s.internalError(w, "queue backup verification", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
