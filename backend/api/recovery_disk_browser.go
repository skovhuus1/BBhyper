package api

import (
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func readRecoveryFileQuery(w http.ResponseWriter, r *http.Request) (compute.RecoveryDiskFileQuery, bool) {
	var query compute.RecoveryDiskFileQuery
	repository := r.PathValue("repository")
	if repository == "" {
		if !decodeBody(w, r, &query, 12<<10) {
			return query, false
		}
		if query.Backup != nil {
			writeError(w, http.StatusBadRequest, "invalid_recovery_disk_files", "Select an observed recovery disk.")
			return query, false
		}
		return query, true
	}
	var selected struct {
		ManifestSHA256 string `json:"manifestSha256"`
		DiskID         string `json:"diskId,omitempty"`
		OffsiteStageID string `json:"offsiteStageId,omitempty"`
		Action         string `json:"action"`
		Device         string `json:"device,omitempty"`
		PathBase64     string `json:"pathBase64,omitempty"`
		Offset         int    `json:"offset,omitempty"`
	}
	if !decodeBody(w, r, &selected, 12<<10) {
		return query, false
	}
	query = compute.RecoveryDiskFileQuery{
		Backup:         &backup.VerificationRequest{RepositoryID: repository, PointID: r.PathValue("point"), ManifestSHA256: selected.ManifestSHA256, Offsite: selected.OffsiteStageID != ""},
		BackupDiskID:   selected.DiskID,
		OffsiteStageID: selected.OffsiteStageID,
		Action:         selected.Action, Device: selected.Device, PathBase64: selected.PathBase64, Offset: selected.Offset,
	}
	if !query.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_file_query", "Select a recovery point with its manifest digest and a valid guest location.")
		return query, false
	}
	return query, true
}

func (s *Server) browseRecoveryDisk(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	query, ok := readRecoveryFileQuery(w, r)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !query.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_recovery_disk_files", "Select an observed recovery disk and guest location.")
		return
	}
	if !s.authorizeBackupFileStage(w, r, user, host, query) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(agent.RecoveryDiskBrowseTimeout + 5*time.Second))
	page, err := s.inventory.BrowseRecoveryDisk(r.Context(), user.OrganizationID, host, query)
	if err == nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, page)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		if query.Backup != nil && writeBackupFileError(w, failure.Code) {
			return
		}
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The host was not found.")
			return
		case "recovery_disk_analysis_changed":
			writeError(w, http.StatusConflict, failure.Code, "The selected disk has changed.")
			return
		case "recovery_disk_files_format":
			writeError(w, http.StatusConflict, failure.Code, "File recovery requires a standalone QCOW2 disk.")
			return
		case "host_busy", "recovery_disk_files_unavailable":
			writeError(w, http.StatusServiceUnavailable, failure.Code, "The host could not read the selected guest location.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		if query.Backup != nil {
			writeError(w, http.StatusConflict, "backup_file_recovery_unsupported", "The agent does not support browsing files from backups.")
			return
		}
		writeError(w, http.StatusConflict, "recovery_disk_files_unsupported", "The agent does not support browsing recovery disks.")
		return
	}
	s.internalError(w, "browse recovery disk", err)
}

func writeBackupFileError(w http.ResponseWriter, code string) bool {
	switch code {
	case "backup_catalog_integrity":
		writeError(w, http.StatusConflict, code, "The recovery metadata or disk could not be verified.")
	case "backup_catalog_missing":
		writeError(w, http.StatusNotFound, code, "The recovery point is no longer available.")
	case "backup_data_disk_missing":
		writeError(w, http.StatusNotFound, code, "The selected data disk is absent from the recovery point.")
	case "backup_file_preparation_expired":
		writeError(w, http.StatusGone, code, "Prepare the off-site files again to continue.")
	case "backup_repository_unavailable":
		writeError(w, http.StatusServiceUnavailable, code, "The registered backup repository is unavailable.")
	default:
		return false
	}
	return true
}
