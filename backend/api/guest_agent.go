package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) getVMGuestAgent(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		writeError(w, http.StatusBadRequest, "invalid_vm", "Provide a valid host and VM identifier.")
		return
	}
	report, err := s.inventory.VMGuestAgent(r.Context(), user.OrganizationID, host, vm)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, report)
	case errors.As(err, &failure) && (failure.Code == "host_not_found" || failure.Code == "vm_not_found"):
		writeError(w, http.StatusNotFound, failure.Code, "The selected host or VM was not found.")
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "vm_guest_agent_unsupported", "The host does not provide guest-agent observations.")
	default:
		writeError(w, http.StatusBadGateway, "vm_guest_agent_unavailable", "The host could not check the guest agent.")
	}
}

func (s *Server) manageDocker(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, hostConsolePermission)
	if !ok {
		return
	}
	if !user.Can(jobs.ContainerManagePermission) || !user.Can("inventory.read") {
		writeError(w, http.StatusForbidden, "permission_denied", "Container administration and inventory access required.")
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	var input compute.DockerRequest
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !agent.ValidID(host) || !agent.ValidID(vm) || !input.Valid() {
		writeError(w, 400, "invalid_docker_request", "Invalid Docker parameters.")
		return
	}
	if input.Action != "list" {
		if err := s.auditConsole(r.Context(), user, vm, "docker."+input.Action+".requested"); err != nil {
			s.internalError(w, "audit Docker request", err)
			return
		}
	}
	result, err := s.inventory.Docker(r.Context(), user.OrganizationID, host, vm, input)
	if err != nil {
		writeError(w, 502, "docker_unavailable", "Check Docker and QEMU guest agent in the VM. Refresh to confirm the outcome.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}
