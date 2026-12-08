package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (s *Server) backupMount(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	var selected struct {
		Action         string `json:"action"`
		ManifestSHA256 string `json:"manifestSha256,omitempty"`
		DiskID         string `json:"diskId,omitempty"`
		Device         string `json:"device,omitempty"`
		OffsiteStageID string `json:"offsiteStageId,omitempty"`
	}
	if !decodeBody(w, r, &selected, 4096) {
		return
	}
	host, repository, point := r.PathValue("id"), r.PathValue("repository"), r.PathValue("point")
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		writeError(w, http.StatusBadRequest, "invalid_backup_mount", "Select a host and a recovery point.")
		return
	}
	operation := compute.BackupMountOperation{Action: selected.Action,
		ID: compute.BackupMountSessionID(user.OrganizationID, user.ID, host, repository, point)}
	if selected.Action == "start" || selected.ManifestSHA256 != "" || selected.OffsiteStageID != "" || selected.DiskID != "" || selected.Device != "" {
		operation.Selection = &compute.BackupMountSelection{
			Source: backup.VerificationRequest{RepositoryID: repository, PointID: point,
				ManifestSHA256: selected.ManifestSHA256, Offsite: selected.OffsiteStageID != ""},
			Device: selected.Device, DiskID: selected.DiskID, OffsiteStageID: selected.OffsiteStageID,
		}
	}
	if !operation.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_mount", "Select a verified recovery point and a valid filesystem.")
		return
	}
	if operation.Selection != nil && operation.Selection.Source.Offsite {
		selection := operation.Selection
		query := compute.RecoveryDiskFileQuery{Backup: &selection.Source, BackupDiskID: selection.DiskID,
			OffsiteStageID: selection.OffsiteStageID, Action: "filesystems"}
		if !s.authorizeBackupFileStage(w, r, user, host, query) {
			return
		}
	}
	if operation.Action != "status" {
		if _, err := s.db.Exec(r.Context(), `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,'requested')`, user.OrganizationID, user.ID, point, "backup.mount."+operation.Action); err != nil {
			s.internalError(w, "record backup mount request", err)
			return
		}
	}
	status, err := s.inventory.BackupMount(r.Context(), user.OrganizationID, host, operation)
	if err == nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, status)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The host was not found.")
			return
		case "backup_mount_conflict":
			writeError(w, http.StatusConflict, failure.Code, "Finish the existing mount before selecting another filesystem.")
			return
		case "backup_mount_unavailable", "host_busy", "host_offline":
			writeError(w, http.StatusServiceUnavailable, "backup_mount_unavailable", "The host could not manage the backup mount.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "backup_mount_unavailable", "The host agent does not support mounting backups.")
		return
	}
	s.internalError(w, "manage backup mount", err)
}
