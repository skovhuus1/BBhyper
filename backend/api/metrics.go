package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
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
	s.writeMetricHistory(w, history, err)
}

func (s *Server) getPhysicalDiskHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "hardware.disks.read")
	if !ok {
		return
	}
	if !user.Can("metrics.read") {
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return
	}
	hostID, diskID := r.PathValue("host"), r.PathValue("disk")
	if !agent.ValidID(hostID) || !compute.ValidMediaDigest(diskID) {
		writeError(w, http.StatusNotFound, "resource_not_found", "The disk was not found.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	history, err := s.inventory.PhysicalDiskHistory(ctx, user.OrganizationID, hostID, diskID, r.URL.Query().Get("period"))
	s.writeMetricHistory(w, history, err)
}

func (s *Server) getZFSPoolHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	if !user.Can("metrics.read") {
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return
	}
	hostID, guid := r.PathValue("id"), r.PathValue("pool")
	if !agent.ValidID(hostID) || !storage.ValidZFSGUID(guid) {
		writeError(w, http.StatusNotFound, "resource_not_found", "The ZFS pool was not found.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	history, err := s.inventory.ZFSPoolHistory(ctx, user.OrganizationID, hostID, guid, r.URL.Query().Get("period"))
	s.writeMetricHistory(w, history, err)
}

func (s *Server) writeMetricHistory(w http.ResponseWriter, history inventory.MetricHistory, err error) {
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
