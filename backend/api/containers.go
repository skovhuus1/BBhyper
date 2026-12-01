package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/container-engine"
)

func (s *Server) submitContainer(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ContainerManagePermission)
	if !ok {
		return
	}
	var body struct {
		ID string `json:"id"`
		container.Request
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	target := r.PathValue("container")
	if body.Action.Provisions() != (target == "") {
		writeError(w, http.StatusBadRequest, "invalid_container", "The operation does not match the container route.")
		return
	}
	if target == "" {
		target = body.ID
	}
	job, err := s.jobs.SubmitContainer(r.Context(), user, r.PathValue("id"), body.ID, target, body.Request)
	if err != nil {
		s.containerError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeContainer(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ContainerManagePermission)
	if !ok {
		return
	}
	if err := s.jobs.ResumeContainer(r.Context(), user, r.PathValue("id")); err != nil {
		s.containerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) containerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_container", "Check the container operation and its confirmation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "container_not_found", "The host, managed container, or job was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "container_conflict", "This operation identifier is already in use.")
	case errors.Is(err, jobs.ErrContainerBusy):
		writeError(w, http.StatusConflict, "container_busy", "The container belongs to an active or unresolved operation.")
	case errors.Is(err, jobs.ErrContainerUnavailable):
		writeError(w, http.StatusConflict, "container_unavailable", "The host does not support container jobs.")
	case errors.Is(err, container.ErrTemplate):
		writeError(w, http.StatusConflict, "container_template_unavailable", "The selected host does not have this template.")
	case errors.Is(err, jobs.ErrContainerPrivilege):
		writeError(w, http.StatusForbidden, "container_privilege_forbidden", "Operating a privileged container requires an additional permission.")
	case errors.Is(err, jobs.ErrContainerResume):
		writeError(w, http.StatusConflict, "container_resume_unavailable", "The container job is not awaiting recovery.")
	default:
		s.internalError(w, "queue container operation", err)
	}
}
