package api

import (
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

func (s *Server) browseRecoveryDisk(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	var query compute.RecoveryDiskFileQuery
	if !decodeBody(w, r, &query, 12<<10) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !query.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_recovery_disk_files", "Select an observed recovery disk and guest location.")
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
		writeError(w, http.StatusConflict, "recovery_disk_files_unsupported", "The agent does not support browsing recovery disks.")
		return
	}
	s.internalError(w, "browse recovery disk", err)
}
