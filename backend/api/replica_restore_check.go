package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getReplicaExercisePoints(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	offset := 0
	if value := r.URL.Query().Get("offset"); value != "" {
		var err error
		offset, err = strconv.Atoi(value)
		if err != nil {
			s.writeReplicaExerciseError(w, jobs.ErrInvalid)
			return
		}
	}
	points, more, err := s.jobs.ReplicaExercisePoints(r.Context(), user.OrganizationID, offset)
	if err != nil {
		s.writeReplicaExerciseError(w, err)
		return
	}
	result := struct {
		Points     []jobs.ReplicaExercisePoint `json:"points"`
		NextOffset int                         `json:"nextOffset,omitempty"`
	}{Points: points}
	if more {
		result.NextOffset = offset + len(points)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) submitReplicaExercise(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	var body struct {
		ID string `json:"id"`
		backup.RestoreCheckSettings
	}
	if !decodeBody(w, r, &body, 8192) {
		return
	}
	job, err := s.jobs.SubmitReplicaExercise(r.Context(), user, body.ID, r.PathValue("point"), body.RestoreCheckSettings)
	if err != nil {
		s.writeReplicaExerciseError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeReplicaExercise(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CheckReplicaRestorePermission)
	if !ok {
		return
	}
	if err := s.jobs.ResumeReplicaExercise(r.Context(), user, r.PathValue("id")); err != nil {
		s.writeReplicaExerciseError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) writeReplicaExerciseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_check", "Provide a valid replica point and exercise settings.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_replica_point_missing", "The replica point or exercise was not found.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_replica_check_unavailable", "The destination host or replica datastore is unavailable for exercises.")
	case errors.Is(err, jobs.ErrBackupCheckBusy):
		writeError(w, http.StatusConflict, "vm_replica_check_busy", "The destination host already has an active replica exercise.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_check_conflict", "This exercise identifier is already in use.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_replica_check_resume_unavailable", "This exercise is not awaiting resumption.")
	case errors.Is(err, jobs.ErrReplicaExercisePermission):
		writeError(w, http.StatusForbidden, "vm_replica_check_permission_revoked", "Replica recovery exercise privileges are required.")
	default:
		s.internalError(w, "manage isolated replica exercise", err)
	}
}
