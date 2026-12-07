package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

func (s *Server) inspectRecoveryDisk(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	var input compute.RecoveryDiskAnalysisRequest
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_recovery_disk_analysis", "Select an observed recovery disk.")
		return
	}
	report, err := s.inventory.InspectRecoveryDisk(r.Context(), user.OrganizationID, host, input)
	if err == nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, report)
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
		case "host_busy", "recovery_disk_analysis_unavailable":
			writeError(w, http.StatusServiceUnavailable, "recovery_disk_analysis_unavailable", "The host could not inspect the selected disk.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "recovery_disk_analysis_unsupported", "The agent does not provide disk analysis.")
		return
	}
	s.internalError(w, "inspect recovery disk", err)
}
