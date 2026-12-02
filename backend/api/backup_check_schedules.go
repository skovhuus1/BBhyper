package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
)

func (s *Server) getBackupCheckSchedules(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupCheckSchedules(r.Context(), user.OrganizationID, r.PathValue("id"))
	if err != nil {
		s.writeBackupCheckScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) saveBackupCheckSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckBackupPermission)
	if !ok {
		return
	}
	var input jobs.BackupCheckScheduleInput
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	result, err := s.jobs.SaveBackupCheckSchedule(r.Context(), user, r.PathValue("id"), r.PathValue("repository"), r.PathValue("vm"), input)
	if err != nil {
		s.writeBackupCheckScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) writeBackupCheckScheduleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_check_schedule", "Provide a valid recovery check schedule.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_check_schedule_changed", "Reload the current schedule and try again.")
	default:
		s.internalError(w, "backup check schedules", err)
	}
}
