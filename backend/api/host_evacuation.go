package api

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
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

func (s *Server) submitHostEvacuation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	var input jobs.HostEvacuationSubmission
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !agent.ValidID(hostID) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_host_evacuation", "Provide a host and the reviewed evacuation and placement revisions.")
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "evacuation_unavailable", "The host evacuation worker is unavailable.")
		return
	}
	ctx := r.Context()
	job, err := s.jobs.ReplayHostEvacuation(ctx, user, hostID, input)
	if errors.Is(err, jobs.ErrNotFound) {
		var preview inventory.HostEvacuationPreview
		preview, err = s.inventory.HostEvacuation(ctx, user.OrganizationID, hostID)
		switch {
		case err != nil:
		case preview.Revision != input.PreviewRevision:
			err = agent.VMError{Code: "evacuation_review_changed"}
		case len(preview.Plan) == 0:
			err = agent.VMError{Code: "evacuation_no_destination"}
		default:
			job, err = s.jobs.SubmitHostEvacuation(ctx, user, hostID, jobs.HostEvacuationRequest{
				HostEvacuationSubmission: input, VMs: preview.Plan,
			})
		}
		if err != nil {
			// A concurrent retry might already have started changing the preview.
			if existing, lookup := s.jobs.ReplayHostEvacuation(ctx, user, hostID, input); lookup == nil {
				job, err = existing, nil
			}
		}
	}
	var rejected agent.VMError
	switch {
	case errors.Is(err, inventory.ErrNotFound), errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrEvacuationActive):
		writeError(w, http.StatusConflict, "evacuation_in_progress", "This host already has an evacuation in progress.")
	case errors.Is(err, jobs.ErrRollingUpdateActive):
		writeError(w, http.StatusConflict, "rolling_update_conflict", "The cluster update is controlling this host.")
	case errors.Is(err, jobs.ErrEvacuationUnavailable):
		writeError(w, http.StatusServiceUnavailable, "evacuation_unavailable", "The host evacuation worker is unavailable.")
	case errors.Is(err, inventory.ErrEvacuationInventory), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusServiceUnavailable, "evacuation_inventory_unavailable", "The current workloads could not be verified.")
	case errors.As(err, &rejected):
		writeError(w, http.StatusConflict, rejected.Code, "Refresh the evacuation preview before starting the job.")
	case err != nil:
		s.internalError(w, "queue host evacuation", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, job)
	}
}
