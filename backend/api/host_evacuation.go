package api

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
)

func (s *Server) hostEvacuation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host_placement", "Provide a valid host identifier.")
		return
	}
	preview, err := s.inventory.HostEvacuation(r.Context(), user.OrganizationID, hostID)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, inventory.ErrEvacuationInventory), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusServiceUnavailable, "evacuation_inventory_unavailable", "The current workloads could not be verified.")
	case err != nil:
		s.internalError(w, "read host evacuation preview", err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, preview)
	}
}
