package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
)

func (s *Server) vmConsolePreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	user, ok := s.authorize(w, r, consolePermission)
	if !ok {
		return
	}
	hostID, vmID := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(hostID) || !agent.ValidID(vmID) {
		writeError(w, http.StatusBadRequest, "invalid_vm", "The host or VM identifier is invalid.")
		return
	}
	frame, err := s.inventory.ConsolePreview(r.Context(), user.OrganizationID, hostID, vmID)
	if err != nil {
		var failure agent.VMError
		if errors.As(err, &failure) && (failure.Code == "vm_not_found" || failure.Code == "host_not_found") {
			writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found on the host.")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "console_preview_unavailable", "The console preview is unavailable.")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(frame)
}
