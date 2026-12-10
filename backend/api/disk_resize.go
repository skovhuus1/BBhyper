package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) resizeVMDisk(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ResizeVMDiskPermission)
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		agent.DiskResize
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitDiskResize(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.DiskResizeRequest{VMID: r.PathValue("vm"), DiskResize: input.DiskResize})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_disk_resize", "Provide the VM revision and the desired capacity in GiB.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrVMAmbiguous):
		writeError(w, http.StatusConflict, "vm_power_ambiguous", "Select the specific host for this VM.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		if input.DataDiskID != "" {
			writeError(w, http.StatusConflict, "vm_data_disk_resize_unsupported", "The host cannot extend the selected VM data disk.")
		} else {
			writeError(w, http.StatusConflict, "vm_disk_resize_unsupported", "The host cannot extend the VM system disk.")
		}
	case err != nil:
		s.internalError(w, "queue VM disk growth", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeDiskResize(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ResizeVMDiskPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeDiskResize(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_disk_resize_not_found", "The disk resize job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_disk_resize_resume_unavailable", "The disk resize job is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM disk growth", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
