package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) getRecoveryPlans(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	plans, err := s.jobs.RecoveryPlans(r.Context(), user.OrganizationID)
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plans)
}

func (s *Server) getRecoveryReplicationSchedules(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	schedules, err := s.jobs.RecoveryReplicationSchedules(r.Context(), user.OrganizationID, r.PathValue("plan"))
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedules)
}

func (s *Server) saveRecoveryPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	var body struct {
		Revision string                 `json:"revision,omitempty"`
		Config   jobs.RecoveryPlanInput `json:"config"`
	}
	if !decodeBody(w, r, &body, 128*1024) {
		return
	}
	plan, err := s.jobs.SaveRecoveryPlan(r.Context(), user, r.PathValue("plan"), body.Revision, body.Config)
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) getRecoveryPlanRuns(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	runs, err := s.jobs.RecoveryPlanRuns(r.Context(), user.OrganizationID, r.PathValue("plan"))
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) startRecoveryPlanExercise(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	var body struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	run, err := s.jobs.StartRecoveryPlanExercise(r.Context(), user, r.PathValue("plan"), body.Revision, body.ID)
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/recovery/plan-runs/"+run.ID)
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) getRecoveryPlanRun(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	run, err := s.jobs.RecoveryPlanRun(r.Context(), user.OrganizationID, r.PathValue("run"))
	if err != nil {
		s.writeRecoveryPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) writeRecoveryPlanError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_recovery_plan", "Provide distinct sites, valid objectives, and dependencies on earlier virtual machines.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_recovery_plan_not_found", "The recovery plan or run was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_recovery_plan_changed", "Reload the recovery plan before applying this change.")
	case errors.Is(err, jobs.ErrRecoveryPlanMapping):
		writeError(w, http.StatusConflict, "vm_recovery_plan_mapping", "A host in the plan does not belong to its selected site.")
	case errors.Is(err, jobs.ErrRecoveryPlanTestNetwork):
		writeError(w, http.StatusBadRequest, "invalid_vm_recovery_plan_network", "Use valid, unique isolated network addresses on each segment for every virtual machine.")
	case errors.Is(err, jobs.ErrRecoveryPlanPoint):
		writeError(w, http.StatusConflict, "vm_recovery_plan_point", "A virtual machine lacks a confirmed replica at its selected destination.")
	case errors.Is(err, jobs.ErrRecoveryPlanRunning):
		writeError(w, http.StatusConflict, "vm_recovery_plan_running", "The recovery plan already has an active exercise.")
	case errors.Is(err, jobs.ErrRecoveryReplicationConflict):
		writeError(w, http.StatusConflict, "vm_recovery_replication_conflict", "Another schedule already controls a replication destination in this plan.")
	case errors.Is(err, jobs.ErrPeerReplicationPermission), errors.As(err, &failure):
		s.writePeerReplicationPlanError(w, err)
	case errors.Is(err, jobs.ErrPowerUnavailable), errors.Is(err, jobs.ErrBackupCheckBusy):
		s.writeReplicaExerciseError(w, err)
	case errors.Is(err, jobs.ErrReplicaExercisePermission):
		writeError(w, http.StatusForbidden, "vm_replica_check_permission_revoked", "Replica recovery exercise privileges are required.")
	default:
		s.internalError(w, "manage recovery plans", err)
	}
}
