package api

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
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
	s.resumeZFSJob(w, r, s.jobs.ResumeZFSChange)
}

func (s *Server) resumeZFSScrub(w http.ResponseWriter, r *http.Request) {
	s.resumeZFSJob(w, r, s.jobs.ResumeZFSScrub)
}

func (s *Server) resumeZFSPoolCreation(w http.ResponseWriter, r *http.Request) {
	s.resumeZFSJob(w, r, s.jobs.ResumeZFSPoolCreation)
}

func (s *Server) resumeZFSJob(w http.ResponseWriter, r *http.Request, resume func(context.Context, auth.User, string) error) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	err := resume(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "zfs_job_not_found", "The ZFS job was not found.")
	case errors.Is(err, jobs.ErrZFSChangeResume):
		writeError(w, http.StatusConflict, "zfs_change_resume_unavailable", "The ZFS job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume ZFS job", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) getZFSScrub(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	host, guid := r.PathValue("id"), r.PathValue("pool")
	if !agent.ValidID(host) || !storage.ValidZFSGUID(guid) {
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool", "Select a valid host and ZFS pool.")
		return
	}
	status, err := s.inventory.ReadZFSScrub(r.Context(), user.OrganizationID, host, guid)
	if err == nil {
		writeJSON(w, http.StatusOK, status)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) && (failure.Code == "host_not_found" || failure.Code == "zfs_pool_not_found") {
		writeError(w, http.StatusNotFound, failure.Code, "The host or ZFS pool was not found.")
		return
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "zfs_scrub_unsupported", "The host agent does not report ZFS scrub status.")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "zfs_scrub_unavailable", "ZFS scrub status could not be read.")
}

func (s *Server) submitZFSScrub(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitZFSScrub(r.Context(), user, r.PathValue("id"), input.ID, r.PathValue("pool"))
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool", "Select a valid host, ZFS pool and operation ID.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "zfs_scrub_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrZFSChangeBusy):
		writeError(w, http.StatusConflict, "zfs_scrub_busy", "This pool already has a queued, running, or unconfirmed scrub.")
	case errors.Is(err, jobs.ErrZFSChangeUnsupported):
		writeError(w, http.StatusConflict, "zfs_scrub_unsupported", "The host agent does not support ZFS scrub.")
	case err != nil:
		s.internalError(w, "queue ZFS scrub", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) getZFSPoolCandidates(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool_create", "Select a valid host.")
		return
	}
	disks, err := s.inventory.ReadZFSPoolCandidates(r.Context(), user.OrganizationID, host)
	if err == nil {
		writeJSON(w, http.StatusOK, disks)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The host was not found.")
			return
		case "zfs_pool_create_unsupported":
			writeError(w, http.StatusConflict, failure.Code, "The host does not support ZFS pool creation.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "zfs_pool_create_unsupported", "The host agent does not offer ZFS candidates.")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "zfs_pool_disks_unavailable", "Candidate disks could not be verified.")
}

func (s *Server) submitZFSPoolCreation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	var input struct {
		ID           string `json:"id"`
		Confirmation string `json:"confirmation"`
		storage.ZFSPoolCreatePlan
	}
	if !decodeBody(w, r, &input, 8192) {
		return
	}
	job, err := s.jobs.SubmitZFSPoolCreation(r.Context(), user, r.PathValue("id"), input.ID, input.ZFSPoolCreatePlan, input.Confirmation)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool_create", "Provide a valid pool plan and confirm its name.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "zfs_pool_create_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrZFSChangeBusy):
		writeError(w, http.StatusConflict, "zfs_pool_create_busy", "This host already has a queued, running, or unconfirmed pool creation.")
	case errors.Is(err, jobs.ErrZFSChangeUnsupported):
		writeError(w, http.StatusConflict, "zfs_pool_create_unsupported", "The host agent does not support ZFS pool creation.")
	case err != nil:
		s.internalError(w, "queue ZFS pool creation", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) closeZFSPoolRecovery(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	var input struct {
		Confirmation string `json:"confirmation"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	err := s.jobs.CloseZFSPoolRecovery(r.Context(), user, r.PathValue("id"), input.Confirmation)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool_create", "Confirm the pool name to close its recovery job.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "zfs_job_not_found", "The ZFS job was not found.")
	case errors.Is(err, jobs.ErrZFSChangeResume):
		writeError(w, http.StatusConflict, "zfs_change_resume_unavailable", "The ZFS job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "close ZFS pool recovery", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
