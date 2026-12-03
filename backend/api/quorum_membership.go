package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
)

func (s *Server) submitQuorumMembership(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	var input struct {
		cluster.MembershipRequest
		Confirmed bool `json:"confirmed,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.Kind == cluster.RemoveMember && !input.Confirmed {
		writeError(w, http.StatusBadRequest, "invalid_quorum_membership", "Confirm the removal of this quorum member.")
		return
	}
	job, err := s.jobs.SubmitQuorumMembership(r.Context(), user, r.PathValue("id"), input.MembershipRequest)
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_quorum_membership", "Check the selected quorum and membership operation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "quorum_membership_conflict", "The quorum operation identifier is already in use.")
	case errors.Is(err, jobs.ErrQuorumMembershipBusy):
		writeError(w, http.StatusConflict, "quorum_membership_busy", "The cluster has an outstanding membership operation.")
	case err != nil:
		s.internalError(w, "queue quorum membership change", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeQuorumMembership(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "clusters.quorum.manage")
	if !ok {
		return
	}
	var input struct {
		Confirmed bool `json:"confirmed"`
	}
	if !decodeBody(w, r, &input, 1024) {
		return
	}
	if !input.Confirmed {
		writeError(w, http.StatusBadRequest, "invalid_quorum_membership", "Confirm resuming the stored quorum operation.")
		return
	}
	switch err := s.jobs.ResumeQuorumMembership(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The quorum membership job was not found.")
	case errors.Is(err, jobs.ErrQuorumMembershipResume):
		writeError(w, http.StatusConflict, "quorum_membership_resume", "The quorum membership job does not await approval.")
	case err != nil:
		s.internalError(w, "resume quorum membership change", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
