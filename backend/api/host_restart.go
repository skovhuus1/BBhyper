package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/update-engine"
)

func (s *Server) submitHostRestart(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	var input struct {
		update.HostRestartCommand
		Confirmed bool `json:"confirmed"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !input.Confirmed {
		writeError(w, http.StatusBadRequest, "invalid_host_restart", "Confirm the restart of this host.")
		return
	}
	job, err := s.jobs.SubmitHostRestart(r.Context(), user, r.PathValue("id"), input.HostRestartCommand)
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_host_restart", "Check the selected host and restart operation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "host_restart_pending", "The restart operation identifier is already in use.")
	case errors.Is(err, jobs.ErrRollingUpdateActive):
		writeError(w, http.StatusConflict, "rolling_update_conflict", "The cluster update is controlling this host.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The host is not ready for the requested restart.")
	case err != nil:
		s.internalError(w, "queue host restart", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}
