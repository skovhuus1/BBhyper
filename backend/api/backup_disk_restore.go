package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupDiskRestoreTargets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_backup_disk_restore", "Provide a valid backup host.")
		return
	}
	storage, err := s.inventory.ListLocalBackupStorage(r.Context(), user.OrganizationID, host)
	writeLocalRepositoryResult(w, storage, err)
}

func (s *Server) getBackupDiskRestoreHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	source := r.URL.Query().Get("offsite")
	if source != "" && source != "false" && source != "true" {
		writeError(w, http.StatusBadRequest, "invalid_backup_disk_restore", "Provide a valid backup source.")
		return
	}
	result, err := s.jobs.BackupDiskRestoreHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"), source == "true")
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_disk_restore", "Provide a valid host, repository and recovery point.")
	case err != nil:
		s.internalError(w, "read backup disk restore history", err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupDiskRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	var input struct {
		ID             string `json:"id"`
		ManifestSHA256 string `json:"manifestSha256"`
		DiskID         string `json:"diskId,omitempty"`
		StorageID      string `json:"storageId,omitempty"`
		Offsite        bool   `json:"offsite,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitBackupDiskRestore(r.Context(), user, r.PathValue("id"), input.ID, backup.DiskRestoreRequest{
		VerificationRequest: backup.VerificationRequest{
			RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: input.ManifestSHA256, Offsite: input.Offsite,
		},
		DiskID: input.DiskID, StorageID: input.StorageID,
	})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_disk_restore", "Provide a valid disk selection and recovery point digest.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_disk_restore_unavailable", "The host is not ready to restore disks.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_disk_restore_conflict", "This restore job identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue backup disk restore", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
