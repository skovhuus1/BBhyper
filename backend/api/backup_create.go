package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) getBackupSourceVMs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_backup_creation", "Provide a valid backup host.")
		return
	}
	vms, err := s.inventory.BackupSourceVMs(r.Context(), user.OrganizationID, host, r.URL.Query().Get("forPlan") == "1")
	if err != nil {
		s.internalError(w, "read backup source VMs", err)
		return
	}
	writeJSON(w, http.StatusOK, vms)
}

func (s *Server) getBackupCreationHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupCreationHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"))
	if errors.Is(err, jobs.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "invalid_backup_creation", "Provide valid backup identifiers.")
	} else if err != nil {
		s.internalError(w, "read backup creation history", err)
	} else {
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupCreation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	var input struct {
		ID       string `json:"id"`
		VMID     string `json:"vmId"`
		Revision string `json:"revision"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitBackupCreation(r.Context(), user, r.PathValue("id"), input.ID, backup.CreationRequest{
		RepositoryID: r.PathValue("repository"), VMID: input.VMID, Revision: input.Revision,
	})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_creation", "Provide a valid source VM and configuration revision.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The source VM was not found on this host.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_create_unavailable", "This host cannot create backups.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The source VM already has an active operation.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_create_conflict", "This backup job identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue local backup creation", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
