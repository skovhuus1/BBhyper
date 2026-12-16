package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/auth"
)

func (s *Server) getLocalAccounts(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, auth.ReadUsersPermission)
	if !ok {
		return
	}
	query := r.URL.Query()
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		var err error
		offset, err = strconv.Atoi(raw)
		if err != nil {
			s.writeLocalAccountError(w, auth.ErrInput)
			return
		}
	}
	directory, err := s.auth.LocalAccounts(r.Context(), actor.OrganizationID, query.Get("search"), offset)
	if err != nil {
		s.writeLocalAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, directory)
}

func (s *Server) createLocalAccount(w http.ResponseWriter, r *http.Request) {
	const action = "auth.user.create"
	actor, ok := s.authorizeWithDenial(w, r, auth.ManageUsersPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, action, "", "denied")
	})
	if !ok {
		return
	}
	var input auth.CreateAccountInput
	if !decodeBody(w, r, &input, 4096) {
		s.recordAuditAttempt(r.Context(), actor, action, "", "failed")
		return
	}
	id, err := s.auth.CreateLocalAccount(r.Context(), actor, input)
	if err != nil {
		s.recordAuditAttempt(r.Context(), actor, action, "", localAccountAuditResult(err))
		s.writeLocalAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) changeLocalAccount(w http.ResponseWriter, r *http.Request) {
	const action = "auth.user.change"
	target := r.PathValue("id")
	actor, ok := s.authorizeWithDenial(w, r, auth.ManageUsersPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, action, target, "denied")
	})
	if !ok {
		return
	}
	var input auth.ChangeAccountInput
	if !decodeBody(w, r, &input, 4096) {
		s.recordAuditAttempt(r.Context(), actor, action, target, "failed")
		return
	}
	if err := s.auth.ChangeLocalAccount(r.Context(), actor, target, input); err != nil {
		s.recordAuditAttempt(r.Context(), actor, action, target, localAccountAuditResult(err))
		s.writeLocalAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func localAccountAuditResult(err error) string {
	if errors.Is(err, auth.ErrAccountDenied) {
		return "denied"
	}
	return "failed"
}

func (s *Server) writeLocalAccountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid_local_account", "Enter a valid local username, password and role.")
	case errors.Is(err, auth.ErrAccountNotFound):
		writeError(w, http.StatusNotFound, "local_account_not_found", "The local account was not found.")
	case errors.Is(err, auth.ErrAccountConflict):
		writeError(w, http.StatusConflict, "local_account_conflict", "The local username already exists.")
	case errors.Is(err, auth.ErrAccountSelf):
		writeError(w, http.StatusConflict, "local_account_self", "An administrator cannot disable or change their own role from the directory.")
	case errors.Is(err, auth.ErrAccountDenied):
		writeError(w, http.StatusForbidden, "local_account_denied", "Managing local users requires administrator access.")
	default:
		s.internalError(w, "local account directory", err)
	}
}

func (s *Server) inventoryAccess(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	target := r.PathValue("id")
	if target == "" {
		target = actor.ID
	}
	items, err := s.auth.InventoryAccess(r.Context(), actor, target)
	if err != nil {
		s.writeLocalAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) changeInventoryAccess(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, auth.ManageUsersPermission)
	if !ok {
		return
	}
	var input auth.InventoryGrant
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	target := r.PathValue("id")
	if err := s.auth.ChangeInventoryGrant(r.Context(), actor, target, input); err != nil {
		s.recordAuditAttempt(r.Context(), actor, "auth.scope.change", target, localAccountAuditResult(err))
		s.writeLocalAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
