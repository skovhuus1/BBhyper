package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/compute-engine"
)

func (s *Server) hostManagementGateway(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_management_gateway", "Provide a valid host identifier.")
		return
	}
	command := agent.ManagementGatewayCommand{Action: "status", ID: compute.NewID()}
	if r.Method == http.MethodPost {
		command = agent.ManagementGatewayCommand{}
		if !decodeBody(w, r, &command, 1024) {
			return
		}
		if command.Action == "status" || !command.Valid() {
			writeError(w, http.StatusBadRequest, "invalid_management_gateway", "Provide a valid management gateway operation.")
			return
		}
	}
	state, err := s.inventory.ManagementGateway(r.Context(), user, host, command)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, state)
	case errors.Is(err, inventory.ErrManagementGatewayAudit):
		s.internalError(w, "record management gateway change", err)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &failure) && (failure.Code == "management_gateway_changed" || failure.Code == "management_gateway_unconfirmed"):
		writeError(w, http.StatusConflict, failure.Code, "The management gateway operation could not be confirmed.")
	case (errors.As(err, &failure) && failure.Code == "management_gateway_unsupported") ||
		(errors.As(err, &response) && response.Status == http.StatusNotFound):
		writeError(w, http.StatusNotImplemented, "management_gateway_unsupported", "The host does not provide management gateway changes.")
	case errors.As(err, &failure) && failure.Code == "management_gateway_local_only":
		writeError(w, http.StatusConflict, failure.Code, "A remote controller connection is required to change this gateway from the panel.")
	case errors.As(err, &failure) && failure.Code == "host_busy":
		writeError(w, http.StatusServiceUnavailable, failure.Code, "Another gateway operation is in progress.")
	default:
		writeError(w, http.StatusBadGateway, "management_gateway_unavailable", "The host could not report its management gateway state.")
	}
}
