package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) getFilesystemSnapshotSources(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		s.writeFilesystemSnapshotPlanError(w, jobs.ErrInvalid)
		return
	}
	sources, err := s.inventory.FilesystemSnapshotSources(r.Context(), user.OrganizationID, host)
	if err != nil {
		s.writeFilesystemSnapshotPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sources)
}

func (s *Server) getFilesystemSnapshotPlans(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	plans, err := s.jobs.FilesystemSnapshotPlans(r.Context(), user.OrganizationID, r.PathValue("id"))
	if err != nil {
		s.writeFilesystemSnapshotPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plans)
}

func (s *Server) saveFilesystemSnapshotPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	var input jobs.FilesystemSnapshotPlanInput
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	plan, err := s.jobs.SaveFilesystemSnapshotPlan(r.Context(), user, r.PathValue("id"), r.PathValue("vm"), input)
	if err != nil {
		s.writeFilesystemSnapshotPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) resumeFilesystemSnapshot(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	switch err := s.jobs.ResumeFilesystemSnapshot(r.Context(), user, r.PathValue("id")); {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "snapshot_job_not_found", "The snapshot job was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "snapshot_job_changed", "Reload the current snapshot job status.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "snapshot_vm_busy", "The virtual machine already has an active operation.")
	default:
		s.internalError(w, "resume filesystem snapshot", err)
	}
}

func (s *Server) writeFilesystemSnapshotPlanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_snapshot_plan", "Provide a five-field UTC cron expression and a positive retention count.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "snapshot_target_not_found", "The BBHyper host or virtual machine was not found.")
	case errors.Is(err, jobs.ErrFilesystemSnapshotPermission):
		writeError(w, http.StatusForbidden, "snapshot_plan_permission", "The required backup permissions are missing.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "snapshot_plan_changed", "Reload the current snapshot plan and try again.")
	default:
		s.internalError(w, "filesystem snapshot plans", err)
	}
}
