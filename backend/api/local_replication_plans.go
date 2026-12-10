package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) getLocalReplicationPlans(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicateLocalDiskPermission)
	if !ok {
		return
	}
	plans, err := s.jobs.LocalReplicationPlans(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("vm"))
	if err != nil {
		s.writeLocalReplicationPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plans)
}

func (s *Server) saveLocalReplicationPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicateLocalDiskPermission)
	if !ok {
		return
	}
	var input jobs.LocalReplicationPlanInput
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	plan, err := s.jobs.SaveLocalReplicationPlan(r.Context(), user, r.PathValue("id"), r.PathValue("vm"), r.PathValue("destination"), input)
	if err != nil {
		s.writeLocalReplicationPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) writeLocalReplicationPlanError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_replication_plan", "Provide a valid destination, a positive interval and an RPO target in minutes.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The host or VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_replication_plan_changed", "Reload the replication plan before editing it.")
	case errors.Is(err, jobs.ErrLocalReplicationPermission):
		writeError(w, http.StatusForbidden, "vm_replication_authorization_revoked", "Local replication privileges are required.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The selected destination is unavailable for replication.")
	default:
		s.internalError(w, "manage local replication plan", err)
	}
}
