package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) selfService(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	user := r.PathValue("user")
	if user == "" {
		user = actor.ID
	}
	var err error
	var result any
	status := 200
	switch r.Method {
	case "GET":
		result, err = s.jobs.SelfService(r.Context(), actor, user)
	case "PUT":
		var body jobs.Approval
		if !decodeBody(w, r, &body, 128<<10) {
			return
		}
		var version string
		version, err = s.jobs.ApproveVMTemplates(r.Context(), actor, user, body)
		result = map[string]string{"revision": version}
	case "POST":
		var body jobs.SelfServiceRequest
		if !decodeBody(w, r, &body, 4096) {
			return
		}
		result, err = s.jobs.OrderVM(r.Context(), actor, body)
		status = 202
	}
	var hostError agent.VMError
	switch {
	case err == nil:
		writeJSON(w, status, result)
	case errors.Is(err, jobs.ErrVMQuota):
		writeError(w, 409, "vm_quota", "The CPU, RAM or storage quota would be exceeded.")
	case errors.Is(err, jobs.ErrVMApproval):
		writeError(w, 403, "permission_denied", "This template is not approved for this account.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, 409, "approval_changed", "The profile or request has changed.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, 404, "not_found", "Account or host unavailable.")
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, 400, "invalid_vm", "Check the template, quota and guest name.")
	case errors.As(err, &hostError):
		writeError(w, 409, hostError.Code, "The approved configuration is unavailable.")
	default:
		s.internalError(w, "self-service VM", err)
	}
}
