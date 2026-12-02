package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
)

func (s *Server) hostSSHAccess(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "hosts.ssh.manage")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_ssh_access", "Provide a valid host identifier.")
		return
	}
	var command agent.SSHAccessCommand
	if r.Method == http.MethodPut {
		if !decodeBody(w, r, &command, 1024) {
			return
		}
		if command.Enabled == nil || !command.Valid() {
			writeError(w, http.StatusBadRequest, "invalid_ssh_access", "Provide the desired SSH state and its current revision.")
			return
		}
	}
	state, err := s.inventory.SSHAccess(r.Context(), user, host, command)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, state)
	case errors.Is(err, inventory.ErrSSHAudit):
		s.internalError(w, "record host SSH access change", err)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &failure) && failure.Code == "ssh_access_changed":
		writeError(w, http.StatusConflict, failure.Code, "SSH access changed on the host. Read the current state and try again.")
	case (errors.As(err, &failure) && failure.Code == "ssh_access_unsupported") ||
		(errors.As(err, &response) && response.Status == http.StatusNotFound):
		writeError(w, http.StatusNotImplemented, "ssh_access_unsupported", "The host does not provide SSH access management.")
	case errors.As(err, &failure) && failure.Code == "host_busy":
		writeError(w, http.StatusServiceUnavailable, failure.Code, "Another SSH operation is in progress.")
	default:
		writeError(w, http.StatusBadGateway, "ssh_access_unavailable", "The host could not confirm its SSH access state.")
	}
}
