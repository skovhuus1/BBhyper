package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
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

func (s *Server) rollingUpdateJobs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "rolling_update_unavailable", "The cluster update worker is unavailable.")
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		result, err := s.jobs.RollingUpdates(ctx, user.OrganizationID)
		if err != nil {
			s.internalError(w, "read cluster update jobs", err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, result)
		return
	}
	if !user.Can("vms.migrate.live") {
		writeError(w, http.StatusForbidden, "permission_denied", "The cluster update requires live migration permission.")
		return
	}
	var input jobs.RollingUpdateApproval
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_rolling_update", "Approve the reviewed host order and reboots.")
		return
	}
	job, err := s.jobs.ReplayRollingUpdate(ctx, user, input)
	if errors.Is(err, jobs.ErrNotFound) {
		var report inventory.RollingUpdatePreflight
		report, err = s.inventory.RollingUpdatePreflight(ctx, user.OrganizationID, input.ClusterID, input.Channel, input.ManifestID)
		if err == nil {
			if report.Ready && report.Revision == input.Revision {
				job, err = s.jobs.SubmitRollingUpdate(ctx, user, jobs.RollingUpdateRequest{Approval: input, Plan: report.ApprovalPlan()})
			} else {
				err = agent.VMError{Code: "rolling_update_plan_changed"}
			}
		}
		if err != nil {
			if existing, lookup := s.jobs.ReplayRollingUpdate(ctx, user, input); lookup == nil {
				job, err = existing, nil
			}
		}
	}
	var rejected agent.VMError
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "rolling_update_cluster_not_found", "The cluster was not found.")
	case errors.Is(err, jobs.ErrRollingUpdateUnavailable):
		writeError(w, http.StatusServiceUnavailable, "rolling_update_unavailable", "The cluster update worker is unavailable.")
	case errors.As(err, &rejected):
		writeError(w, http.StatusConflict, rejected.Code, "Review the cluster before starting the update.")
	default:
		if err == nil {
			w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
			w.Header().Set("Cache-Control", "no-store")
		}
		s.writeUpdateJob(w, job, err)
	}
}
