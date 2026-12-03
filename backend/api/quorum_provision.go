package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
)

func (s *Server) requestQuorumCertificates(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	var input struct {
		ID        string `json:"id"`
		HostID    string `json:"hostId"`
		ClientURL string `json:"clientUrl"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	command, err := s.jobs.QuorumCertificateRequest(r.Context(), user, r.PathValue("id"), input.HostID, input.ID, input.ClientURL)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "quorum_certificate_invalid", "The host or quorum client address is invalid.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrQuorumReservation):
		writeError(w, http.StatusConflict, "quorum_provision_reservation", "The membership reservation is unavailable.")
	case err != nil:
		s.internalError(w, "validate quorum certificate request", err)
	default:
		requests, err := s.inventory.QuorumCertificates(r.Context(), user.OrganizationID, input.HostID, command)
		var httpError *agent.HTTPError
		switch {
		case errors.As(err, &httpError) && httpError.Status == http.StatusNotFound:
			writeError(w, http.StatusConflict, "quorum_certificate_agent", "Update the host agent to generate certificate requests.")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "quorum_certificate_unavailable", "The host did not confirm the certificate requests.")
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, requests)
		}
	}
}

func (s *Server) submitQuorumProvision(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	var input struct {
		ID     string                        `json:"id"`
		HostID string                        `json:"hostId"`
		Bundle cluster.QuorumProvisionBundle `json:"bundle"`
	}
	defer input.Bundle.Clear()
	if !decodeBody(w, r, &input, cluster.MaxQuorumProvision) {
		return
	}
	job, err := s.jobs.SubmitQuorumProvision(r.Context(), user, r.PathValue("id"), input.HostID, input.ID, input.Bundle)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "quorum_provision_invalid", "The certificate bundle does not match the selected host and reservation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrQuorumReservation):
		writeError(w, http.StatusConflict, "quorum_provision_reservation", "The membership reservation is unavailable.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "quorum_provision_conflict", "This provisioning job ID belongs to another request.")
	case errors.Is(err, jobs.ErrQuorumMembershipBusy):
		writeError(w, http.StatusConflict, "quorum_membership_busy", "The cluster has an outstanding membership operation.")
	case err != nil:
		s.internalError(w, "queue quorum provisioning", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeQuorumProvision(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	switch err := s.jobs.ResumeQuorumProvision(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The provisioning job was not found.")
	case errors.Is(err, jobs.ErrQuorumMembershipResume):
		writeError(w, http.StatusConflict, "quorum_membership_resume", "The provisioning job is not ready to resume.")
	case err != nil:
		s.internalError(w, "resume quorum provisioning", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
