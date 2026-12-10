package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/storage-engine"
)

func (s *Server) getLocalDatastores(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.LocalDatastorePermission)
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) {
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
		return
	}
	result, err := s.inventory.ListLocalDatastores(r.Context(), user.OrganizationID, hostID)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case failure.Code == "local_datastore_unsupported" || errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusConflict, "local_datastore_unsupported", "The host does not manage local datastores.")
	default:
		writeError(w, http.StatusServiceUnavailable, "local_datastore_unavailable", "The host could not verify its local disks.")
	}
}

func (s *Server) submitLocalDatastoreChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.LocalDatastorePermission)
	if !ok {
		return
	}
	var input struct {
		ID           string `json:"id"`
		Confirmation string `json:"confirmation"`
		storage.LocalDatastoreChange
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitLocalDatastoreChange(r.Context(), user, r.PathValue("id"), input.ID, input.Confirmation, input.LocalDatastoreChange)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_local_datastore_change", "Provide a valid datastore change and confirm the exact name.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "local_datastore_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrLocalDatastoreBusy):
		writeError(w, http.StatusConflict, "local_datastore_busy", "This host already has a queued, running or unconfirmed datastore change.")
	case errors.Is(err, jobs.ErrLocalDatastoreUnsupported):
		writeError(w, http.StatusConflict, "local_datastore_unsupported", "The host does not manage local datastores.")
	case err != nil:
		s.internalError(w, "queue local datastore change", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeLocalDatastoreChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.LocalDatastorePermission)
	if !ok {
		return
	}
	switch err := s.jobs.ResumeLocalDatastoreChange(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The job was not found.")
	case errors.Is(err, jobs.ErrLocalDatastoreResume):
		writeError(w, http.StatusConflict, "local_datastore_resume_unavailable", "The job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume local datastore change", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
