package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) getFilesystemSnapshotRestores(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	history, err := s.jobs.FilesystemSnapshotRestores(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("generation"), r.URL.Query().Get("jobId"))
	if err != nil {
		s.writeSnapshotRestoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func (s *Server) getFilesystemSnapshotGenerations(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.FilesystemSnapshotGenerations(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("vm"))
	if err != nil {
		s.writeSnapshotRestoreError(w, err)
		return
	}
	result.ReplaceCapable = result.ReplaceCapable && user.Can(jobs.DeleteDiskPermission) && user.Can(jobs.RestoreBackupPermission)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) submitFilesystemSnapshotRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	var input jobs.FilesystemSnapshotRestoreInput
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitFilesystemSnapshotRestore(r.Context(), user, r.PathValue("id"), r.PathValue("generation"), input)
	if err != nil {
		s.writeSnapshotRestoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeFilesystemSnapshotRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	if err := s.jobs.ResumeFilesystemSnapshotRestore(r.Context(), user, r.PathValue("id")); err != nil {
		s.writeSnapshotRestoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

func (s *Server) writeSnapshotRestoreError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_snapshot_restore", "Provide a confirmed generation, current source revision and valid destination configuration.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "snapshot_restore_not_found", "The host, snapshot generation or restore job was not found.")
	case errors.Is(err, jobs.ErrFilesystemSnapshotPermission):
		writeError(w, http.StatusForbidden, "snapshot_restore_permission", "The required restore permission is missing.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "snapshot_restore_conflict", "The destination or restore job state conflicts with this request.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "snapshot_vm_busy", "The source VM already has an active operation.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The source VM is not ready for snapshot restoration.")
	default:
		s.internalError(w, "filesystem snapshot restore", err)
	}
}
