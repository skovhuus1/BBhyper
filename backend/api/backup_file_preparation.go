package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (s *Server) getBackupFilePreparationHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.jobs.BackupFilePreparationHistory(r.Context(), user, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"))
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_file_preparation", "Select a valid off-site recovery point.")
	case err != nil:
		s.internalError(w, "read backup file preparations", err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupFilePreparation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	var selected struct {
		ID             string `json:"id"`
		ManifestSHA256 string `json:"manifestSha256"`
	}
	if !decodeBody(w, r, &selected, 4096) {
		return
	}
	source := backup.VerificationRequest{
		RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: selected.ManifestSHA256, Offsite: true,
	}
	job, err := s.jobs.SubmitBackupFilePreparation(r.Context(), user, r.PathValue("id"), selected.ID, source)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_file_preparation", "Select an off-site recovery point and its manifest digest.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_file_preparation_conflict", "This preparation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_file_preparation_unavailable", "The host cannot prepare off-site files.")
	case err != nil:
		s.internalError(w, "queue backup file preparation", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) authorizeBackupFileStage(w http.ResponseWriter, r *http.Request, user auth.User, host string, query compute.RecoveryDiskFileQuery) bool {
	if query.OffsiteStageID == "" {
		return true
	}
	err := s.jobs.RequirePreparedBackupFiles(r.Context(), user, host, query.OffsiteStageID, *query.Backup)
	if errors.Is(err, jobs.ErrNotFound) {
		writeBackupFileError(w, "backup_file_preparation_expired")
		return false
	}
	if err != nil {
		s.internalError(w, "authorize off-site file recovery", err)
		return false
	}
	return true
}
