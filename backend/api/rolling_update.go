package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/update-engine"
)

func (s *Server) rollingUpdatePreflight(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	query := r.URL.Query()
	clusterID, channel, manifestID := query.Get("clusterId"), query.Get("channel"), query.Get("manifestId")
	if !agent.ValidID(clusterID) || !update.ValidChannel(channel) || !update.ValidID(manifestID) {
		writeError(w, http.StatusBadRequest, "invalid_rolling_update_preflight", "Select an enrolled cluster and an update manifest.")
		return
	}
	report, err := s.inventory.RollingUpdatePreflight(r.Context(), user.OrganizationID, clusterID, channel, manifestID)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "rolling_update_cluster_not_found", "The cluster was not found.")
	case err != nil:
		s.internalError(w, "verify cluster update prerequisites", err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, report)
	}
}
