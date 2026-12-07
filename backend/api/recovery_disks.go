package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
)

func (s *Server) getRecoveryDisks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_recovery_disks", "Select a valid host.")
		return
	}
	result, err := s.inventory.ReadRecoveryDisks(r.Context(), user.OrganizationID, host)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
			return
		case "host_busy", "recovery_disks_unavailable":
			writeError(w, http.StatusServiceUnavailable, "recovery_disks_unavailable", "The host could not inspect its recovery disks.")
			return
		}
	}
	var status *agent.HTTPError
	if errors.As(err, &status) && status.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "recovery_disks_unsupported", "The host agent does not provide recovery disk inventory.")
		return
	}
	s.internalError(w, "read recovery disks", err)
}
