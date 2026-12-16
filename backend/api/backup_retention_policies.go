package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) getBackupRetentionPolicies(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	policies, err := s.jobs.BackupRetentionPolicies(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"))
	if err != nil {
		s.backupRetentionPolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policies)
}

func (s *Server) saveBackupRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorizeNamespace(w, r, jobs.RetainBackupsPermission)
	if !ok {
		return
	}
	var input jobs.BackupRetentionPolicyInput
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	policy, err := s.jobs.SaveBackupRetentionPolicy(r.Context(), user, r.PathValue("id"), r.PathValue("repository"), input)
	if err != nil {
		s.backupRetentionPolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (s *Server) backupRetentionPolicyError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_retention_policy", "Provide valid retention limits and a five-field UTC schedule.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_retention_policy_changed", "This policy was changed. Reload it before saving.")
	case errors.Is(err, jobs.ErrBackupRetentionScope):
		writeError(w, http.StatusConflict, "backup_retention_scope", "An enabled retention policy already covers this scope.")
	case errors.As(err, &failure) && failure.Code == "backup_retention_permission":
		writeError(w, http.StatusForbidden, failure.Code, "The backup retention permission is required.")
	default:
		s.internalError(w, "manage backup retention policies", err)
	}
}
