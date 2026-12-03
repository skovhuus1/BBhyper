package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/storage-engine"
)

func (s *Server) getZFSDatasets(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	hostID, poolGUID := r.PathValue("id"), r.PathValue("pool")
	if !agent.ValidID(hostID) || !storage.ValidZFSGUID(poolGUID) {
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool", "Select a valid host and ZFS pool.")
		return
	}
	result, err := s.inventory.ReadZFSDatasets(r.Context(), user.OrganizationID, hostID, poolGUID)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
			return
		case "zfs_pool_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The imported ZFS pool was not found on this host.")
			return
		case "host_busy", "zfs_datasets_unavailable":
			writeError(w, http.StatusServiceUnavailable, "zfs_datasets_unavailable", "ZFS datasets could not be read.")
			return
		}
	}
	var status *agent.HTTPError
	if errors.As(err, &status) && status.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "zfs_datasets_unsupported", "The host agent does not provide ZFS dataset inventory.")
		return
	}
	s.internalError(w, "read ZFS datasets", err)
}

func (s *Server) submitZFSChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		storage.ZFSChange
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.PoolGUID != r.PathValue("pool") {
		writeError(w, http.StatusBadRequest, "invalid_zfs_change", "Select the pool from the same dataset inventory.")
		return
	}
	job, err := s.jobs.SubmitZFSChange(r.Context(), user, r.PathValue("id"), input.ID, input.ZFSChange)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_zfs_change", "Provide a valid ZFS dataset change.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "zfs_change_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrZFSChangeBusy):
		writeError(w, http.StatusConflict, "zfs_change_busy", "This dataset already has a queued, running, or unconfirmed change.")
	case errors.Is(err, jobs.ErrZFSChangeUnsupported):
		writeError(w, http.StatusConflict, "zfs_change_unsupported", "The host agent does not support ZFS dataset changes.")
	case err != nil:
		s.internalError(w, "queue ZFS dataset change", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeZFSChange(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeZFSChange(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "zfs_job_not_found", "The ZFS job was not found.")
	case errors.Is(err, jobs.ErrZFSChangeResume):
		writeError(w, http.StatusConflict, "zfs_change_resume_unavailable", "The ZFS job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume ZFS dataset change", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
