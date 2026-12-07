package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
)

const registerOwnershipPermission = "vms.ownership.register"

func (s *Server) getVMOwnershipRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, registerOwnershipPermission)
	if !ok {
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		s.replyVMOwnershipError(w, jobs.ErrInvalid)
		return
	}
	view, err := s.inventory.VMOwnershipRegistration(r.Context(), user.OrganizationID, host, vm)
	if err != nil {
		s.replyVMOwnershipError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) submitVMOwnershipRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, registerOwnershipPermission)
	if !ok {
		return
	}
	var input struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if s.jobs == nil {
		s.replyVMOwnershipError(w, jobs.ErrLiveMigrationUnavailable)
		return
	}
	job, err := s.jobs.SubmitVMOwnershipRegistration(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMOwnershipRegistrationRequest{VMID: r.PathValue("vm"), Revision: input.Revision})
	if err != nil {
		s.replyVMOwnershipError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeVMOwnershipRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, registerOwnershipPermission)
	if !ok {
		return
	}
	if s.jobs == nil {
		s.replyVMOwnershipError(w, jobs.ErrLiveMigrationUnavailable)
		return
	}
	if err := s.jobs.ResumeVMOwnershipRegistration(r.Context(), user, r.PathValue("id")); err != nil {
		s.replyVMOwnershipError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) replyVMOwnershipError(w http.ResponseWriter, err error) {
	var host agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_ownership_registration", "Provide a VM and its current definition revision.")
	case errors.Is(err, jobs.ErrNotFound), errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_ownership_not_found", "The VM or registration job was not found.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_ownership_registration_changed", "Reload the registration state.")
	case errors.Is(err, jobs.ErrLiveMigrationUnavailable), errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusServiceUnavailable, "vm_ownership_unavailable", "Registration is unavailable on this host.")
	case errors.As(err, &host):
		writeError(w, http.StatusConflict, host.Code, "The VM cannot be registered in its current state.")
	default:
		s.internalError(w, "read or update VM ownership registration", err)
	}
}
