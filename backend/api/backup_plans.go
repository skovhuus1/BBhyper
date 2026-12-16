package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
)

func (s *Server) getBackupPlans(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupPlans(r.Context(), user.OrganizationID, r.PathValue("id"))
	if err != nil {
		s.writeBackupPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) saveBackupPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	var input jobs.BackupPlanInput
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	result, err := s.jobs.SaveBackupPlan(r.Context(), user, r.PathValue("id"), r.PathValue("repository"), r.PathValue("vm"), input)
	if err != nil {
		s.writeBackupPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) writeBackupPlanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_plan", "Provide a valid backup plan and five-field UTC cron expression.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrBackupPlanPermission):
		writeError(w, http.StatusForbidden, "backup_plan_permission", "The required backup permissions are missing.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_plan_changed", "Reload the current backup plan and try again.")
	default:
		s.internalError(w, "backup plans", err)
	}
}

func (s *Server) protection(w http.ResponseWriter, r *http.Request) {
	perm := backupReadPermission
	if r.Method == "PUT" {
		perm = jobs.CreateBackupPermission
	}
	user, ok := s.authorize(w, r, perm)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if r.Method == "PUT" {
		var settings jobs.ProtectionSettings
		if !decodeBody(w, r, &settings, 4096) {
			return
		}
		if err := s.jobs.SetProtection(r.Context(), user, host, r.PathValue("vm"), settings); err != nil {
			s.writeBackupPlanError(w, err)
			return
		}
		writeJSON(w, 200, true)
		return
	}
	result, err := s.jobs.Protection(r.Context(), user.OrganizationID, host)
	if err != nil {
		s.writeBackupPlanError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
