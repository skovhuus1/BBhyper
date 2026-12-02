package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) setVMDiskLimits(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.SetVMDiskLimitsPermission)
	if !ok {
		return
	}
	var input struct {
		ID       string              `json:"id"`
		Revision string              `json:"revision"`
		Limits   *compute.DiskLimits `json:"diskLimits"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.Limits == nil {
		writeError(w, http.StatusBadRequest, "invalid_vm_disk_limits", "Provide a diskLimits object.")
		return
	}
	job, err := s.jobs.SubmitDiskLimits(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.DiskLimitsRequest{VMID: r.PathValue("vm"), DiskLimitsChange: agent.DiskLimitsChange{
			Revision: input.Revision, Limits: *input.Limits,
		}})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_disk_limits", "Provide the VM revision and supported disk I/O limits.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrVMAmbiguous):
		writeError(w, http.StatusConflict, "vm_power_ambiguous", "Select the specific host for this VM.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_disk_limits_unsupported", "The host cannot apply disk I/O limits.")
	case err != nil:
		s.internalError(w, "queue VM disk I/O limits", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeDiskLimits(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.SetVMDiskLimitsPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeDiskLimits(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_disk_limits_not_found", "The disk limits job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_disk_limits_resume_unavailable", "The disk limits job is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM disk I/O limits", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
