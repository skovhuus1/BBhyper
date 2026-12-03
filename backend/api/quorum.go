package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
)

func (s *Server) getQuorumObservation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_quorum_host", "Provide a valid host identifier.")
		return
	}
	status, err := s.inventory.QuorumObservation(r.Context(), user.OrganizationID, host)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, status)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "quorum_status_unsupported", "The host agent does not provide quorum observations.")
	default:
		writeError(w, http.StatusBadGateway, "quorum_host_unavailable", "The host agent could not confirm the quorum observation.")
	}
}
