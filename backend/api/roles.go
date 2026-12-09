package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/auth"
)

func (s *Server) saveCustomRole(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	action, status := "auth.role.create", http.StatusCreated
	if id != "" {
		action, status = "auth.role.update", http.StatusOK
	}
	actor, ok := s.authorizeWithDenial(w, r, auth.ManageRolesPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, action, id, "denied")
	})
	if !ok {
		return
	}
	var input auth.SaveCustomRoleInput
	if !decodeBody(w, r, &input, 24<<10) {
		s.recordAuditAttempt(r.Context(), actor, action, id, "failed")
		return
	}
	role, err := s.auth.SaveCustomRole(r.Context(), actor, id, input)
	if err != nil {
		s.recordAuditAttempt(r.Context(), actor, action, id, localAccountAuditResult(err))
		s.writeCustomRoleError(w, err)
		return
	}
	writeJSON(w, status, role)
}

func (s *Server) deleteCustomRole(w http.ResponseWriter, r *http.Request) {
	const action = "auth.role.delete"
	id := r.PathValue("id")
	actor, ok := s.authorizeWithDenial(w, r, auth.ManageRolesPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, action, id, "denied")
	})
	if !ok {
		return
	}
	var input struct {
		Revision int `json:"revision"`
	}
	if !decodeBody(w, r, &input, 1024) {
		s.recordAuditAttempt(r.Context(), actor, action, id, "failed")
		return
	}
	if err := s.auth.DeleteCustomRole(r.Context(), actor, id, input.Revision); err != nil {
		s.recordAuditAttempt(r.Context(), actor, action, id, localAccountAuditResult(err))
		s.writeCustomRoleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) writeCustomRoleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid_custom_role", "Provide a valid custom role name, permissions and revision.")
	case errors.Is(err, auth.ErrRoleNotFound):
		writeError(w, http.StatusNotFound, "custom_role_not_found", "The custom role was not found.")
	case errors.Is(err, auth.ErrRoleExists):
		writeError(w, http.StatusConflict, "custom_role_exists", "This role name is already in use.")
	case errors.Is(err, auth.ErrRoleChanged):
		writeError(w, http.StatusConflict, "custom_role_changed", "Reload the role before changing it again.")
	case errors.Is(err, auth.ErrRoleInUse):
		writeError(w, http.StatusConflict, "custom_role_in_use", "Assign another role to these users before deleting this role.")
	case errors.Is(err, auth.ErrAccountDenied):
		writeError(w, http.StatusForbidden, "custom_role_denied", "Managing roles requires administrator access.")
	default:
		s.internalError(w, "custom roles", err)
	}
}
