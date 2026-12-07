package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
)

func (s *Server) getQuorumRecovery(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_quorum_recovery", "Select a valid recovery host.")
		return
	}
	report, err := s.inventory.QuorumRecovery(r.Context(), user.OrganizationID, host)
	if err != nil {
		s.quorumRecoveryError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) verifyQuorumRecovery(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	var input agent.RecoveryVerificationRequest
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_quorum_recovery", "Select the recovered VM and its owner.")
		return
	}
	receipt, err := s.inventory.VerifyQuorumRecovery(r.Context(), user.OrganizationID, host, input)
	if err != nil {
		s.quorumRecoveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) quorumRecoveryError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
			return
		case "quorum_recovery_vm_unavailable":
			writeError(w, http.StatusNotFound, failure.Code, "The recovered VM was not found on this host.")
			return
		case "quorum_recovery_writer_changed", "quorum_recovery_disk_unconfirmed",
			"quorum_recovery_administrator_required", "quorum_recovery_finalizing":
			writeError(w, http.StatusConflict, failure.Code, "The host could not verify the VM in its current state.")
			return
		case "quorum_recovery_unsupported":
			writeError(w, http.StatusNotImplemented, failure.Code, "This host does not provide quorum recovery.")
			return
		case "host_busy", "quorum_recovery_unavailable":
			writeError(w, http.StatusServiceUnavailable, "quorum_recovery_unavailable", "The host could not confirm quorum recovery.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		writeError(w, http.StatusNotImplemented, "quorum_recovery_unsupported", "The host agent does not provide quorum recovery.")
		return
	}
	s.internalError(w, "read or verify quorum recovery", err)
}
