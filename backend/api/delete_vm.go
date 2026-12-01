package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

const deleteVMPermission = "vms.delete"

func (s *Server) deleteVM(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, deleteVMPermission)
	if !ok {
		return
	}
	var input struct {
		ID          string `json:"id"`
		Revision    string `json:"revision"`
		ConfirmName string `json:"confirmName"`
		DiskPolicy  string `json:"diskPolicy"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitDeleteVM(r.Context(), user, r.PathValue("id"), input.ID, jobs.VMDeleteRequest{
		VMID: r.PathValue("vm"), VMDelete: agent.VMDelete{Revision: input.Revision, Name: input.ConfirmName, DiskPolicy: input.DiskPolicy},
	})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_delete", "Confirm the VM name, revision and disk policy.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrVMAmbiguous):
		writeError(w, http.StatusConflict, "vm_power_ambiguous", "Select the specific host for this VM.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_delete_unavailable", "The host cannot delete the VM.")
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "vm_delete_disk_forbidden", "Deleting VM disks requires an additional permission.")
	case err != nil:
		s.internalError(w, "queue VM deletion", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeVMDeletion(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, deleteVMPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeDeleteVM(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_deletion_not_found", "The VM deletion job was not found.")
	case errors.Is(err, jobs.ErrDeleteResume):
		writeError(w, http.StatusConflict, "vm_delete_resume_unavailable", "The deletion job is not awaiting recovery.")
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "vm_delete_disk_forbidden", "Deleting VM disks requires an additional permission.")
	case err != nil:
		s.internalError(w, "resume VM deletion", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
