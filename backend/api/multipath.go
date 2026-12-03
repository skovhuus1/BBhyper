package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/storage-engine"
)

func (s *Server) submitMultipathChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeMultipathPermission)
	if !ok {
		return
	}
	var input struct {
		ID           string `json:"id"`
		Confirmation string `json:"confirmation,omitempty"`
		storage.MultipathPathChange
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitMultipathChange(r.Context(), user, r.PathValue("id"), input.ID, input.MultipathPathChange, input.Confirmation)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_multipath_change", "Select and confirm the exact SAN path.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "multipath_job_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrMultipathBusy):
		writeError(w, http.StatusConflict, "multipath_busy", "This LUN already has an active or unconfirmed change.")
	case errors.Is(err, jobs.ErrMultipathUnsupported):
		writeError(w, http.StatusConflict, "multipath_path_changed", "The host inventory no longer confirms the selected path revision.")
	case err != nil:
		s.internalError(w, "queue multipath path change", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeMultipathChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeMultipathPermission)
	if !ok {
		return
	}
	switch err := s.jobs.ResumeMultipathChange(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The multipath operation was not found.")
	case errors.Is(err, jobs.ErrMultipathResume):
		writeError(w, http.StatusConflict, "multipath_resume_unavailable", "The path operation is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume multipath path change", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
