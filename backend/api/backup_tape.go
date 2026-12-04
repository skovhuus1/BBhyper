package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupTapeInventory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, "backups.read")
	if !ok {
		return
	}
	host := r.PathValue("id")
	query := agent.BackupTapeQuery{SetID: r.PathValue("repository")}
	if offset := r.URL.Query().Get("offset"); offset != "" {
		count, err := strconv.Atoi(offset)
		if err != nil {
			s.writeBackupTapeError(w, jobs.ErrInvalid)
			return
		}
		query.Offset = count
	}
	if !agent.ValidID(host) || !query.Valid() {
		s.writeBackupTapeError(w, jobs.ErrInvalid)
		return
	}
	result, err := s.inventory.BackupTapeInventory(r.Context(), user.OrganizationID, host, query)
	if err != nil {
		s.writeBackupTapeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) registerTapeRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, jobs.ManageBackupTape)
	if !ok {
		return
	}
	var input backup.TapeRepositoryRegistration
	defer func() { input.RecoveryIdentity = "" }()
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		s.writeBackupTapeError(w, jobs.ErrInvalid)
		return
	}
	if err := s.inventory.RegisterTapeRepository(r.Context(), user.OrganizationID, host, input); err != nil {
		s.writeBackupTapeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": input.RepositoryID})
}

func (s *Server) getBackupTapeHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.read")
	if !ok {
		return
	}
	result, err := s.jobs.BackupTapeHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"))
	if err != nil {
		s.writeBackupTapeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) submitBackupTape(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ManageBackupTape)
	if !ok {
		return
	}
	var body struct {
		ID string `json:"id"`
		backup.TapeVolumeCommand
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	body.RepositoryID = r.PathValue("repository")
	job, err := s.jobs.SubmitBackupTape(r.Context(), user, r.PathValue("id"), body.ID, body.TapeVolumeCommand)
	if err != nil {
		s.writeBackupTapeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeBackupTape(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ManageBackupTape)
	if !ok {
		return
	}
	if err := s.jobs.ResumeBackupTape(r.Context(), user, r.PathValue("id")); err != nil {
		s.writeBackupTapeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) writeBackupTapeError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_tape", "Provide a valid tape repository or volume operation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "backup_tape_not_found", "The tape resource or job was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_tape_conflict", "The job cannot be submitted or resumed with this request.")
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_tape_unavailable", "This host does not support tape backup.")
	case errors.As(err, &failure):
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
		case "backup_tape_permission":
			writeError(w, http.StatusForbidden, failure.Code, "The tape management permission is required.")
		case "backup_tape_drive_unavailable", "backup_tape_media", "backup_tape_busy", "backup_tape_registration_failed", "backup_tape_unavailable":
			writeError(w, http.StatusConflict, failure.Code, "The tape operation could not be completed on the host.")
		default:
			writeError(w, http.StatusServiceUnavailable, "backup_tape_unavailable", "The selected host could not complete the tape request.")
		}
	default:
		s.internalError(w, "backup tape request", err)
	}
}
