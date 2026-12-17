package api

import (
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) previewBackupRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	var body struct {
		Policy         backup.RetentionPolicy `json:"policy"`
		AsOf           time.Time              `json:"asOf"`
		Offset         int                    `json:"offset"`
		ExpectedPlanID string                 `json:"expectedPlanId"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	if body.AsOf.IsZero() && body.Offset == 0 && body.ExpectedPlanID == "" {
		body.AsOf = time.Now()
	}
	host := r.PathValue("id")
	query := backup.RetentionPreviewQuery{RepositoryID: r.PathValue("repository"), Policy: body.Policy,
		AsOf: body.AsOf.UTC(), Offset: body.Offset, ExpectedPlanID: body.ExpectedPlanID}
	if !agent.ValidID(host) || !query.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_retention", "Provide a valid retention policy and preview page.")
		return
	}
	page, err := s.inventory.PreviewBackupRetention(r.Context(), user.OrganizationID, host, query)
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, page)
	case errors.As(err, &failure):
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
		case "backup_retention_changed", "backup_retention_busy", "backup_catalog_integrity":
			writeError(w, http.StatusConflict, failure.Code, "The host could not confirm the requested retention preview.")
		case "backup_repository_unavailable", "host_busy", "host_unavailable":
			writeError(w, http.StatusServiceUnavailable, failure.Code, "The backup repository is temporarily unavailable.")
		default:
			writeError(w, http.StatusBadGateway, "backup_retention_unavailable", "The host could not preview retention.")
		}
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_retention_unavailable", "This agent version does not support retention.")
	default:
		writeError(w, http.StatusBadGateway, "backup_retention_unavailable", "The host could not preview retention.")
	}
}

func (s *Server) getBackupRetentionHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupRetentionHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"))
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_retention", "Provide valid backup retention identifiers.")
	case err != nil:
		s.internalError(w, "read backup retention history", err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) resumeBackupRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeBackupRetention(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The backup retention job was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_retention_resume", "This retention job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume backup retention", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) submitBackupRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	var body struct {
		ID        string                            `json:"id"`
		Operation string                            `json:"operation"`
		Run       *backup.RetentionRun              `json:"run"`
		Change    *backup.RetentionProtectionChange `json:"change"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	input := backup.RetentionRequest{RepositoryID: r.PathValue("repository"), Operation: body.Operation, Run: body.Run, Change: body.Change}
	job, err := s.jobs.SubmitBackupRetention(r.Context(), user, r.PathValue("id"), body.ID, input)
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_retention", "Provide a valid approved preview or supported repository operation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_retention_conflict", "The job ID is already in use.")
	case errors.As(err, &failure) && failure.Code == "backup_retention_unavailable":
		writeError(w, http.StatusConflict, failure.Code, "This host cannot run backup retention.")
	case errors.As(err, &failure) && failure.Code == "backup_retention_permission":
		writeError(w, http.StatusForbidden, failure.Code, "The backup retention permission is required.")
	case err != nil:
		s.internalError(w, "queue backup retention", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
