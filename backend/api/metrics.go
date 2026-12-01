package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
)

func (s *Server) getMetricHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "metrics.read")
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) {
		writeError(w, http.StatusNotFound, "resource_not_found", "The resource was not found.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	history, err := s.inventory.MetricHistory(ctx, user.OrganizationID, id, r.URL.Query().Get("period"))
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource_not_found", "The resource was not found.")
	case errors.Is(err, inventory.ErrMetricPeriod):
		writeError(w, http.StatusBadRequest, "invalid_metric_period", "The requested metric period is not supported.")
	case err != nil:
		s.internalError(w, "read resource metric history", err)
	default:
		writeJSON(w, http.StatusOK, history)
	}
}
