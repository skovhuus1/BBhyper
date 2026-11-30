package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/media"
)

func (s *Server) submitISOs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.import")
	if !ok {
		return
	}
	var input struct {
		Items []jobs.ISOInput `json:"items"`
	}
	if !decodeBody(w, r, &input, 160*1024) {
		return
	}
	data, err := s.jobs.SubmitISOs(r.Context(), user, r.PathValue("id"), input.Items)
	var invalid media.Error
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Code, "Check the ISO filename, HTTPS source and SHA256.")
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_iso", "Send one to thirty ISO entries with unique IDs and filenames.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "iso_conflict", "An operation identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue ISO downloads", err)
	default:
		writeJSON(w, http.StatusAccepted, data)
	}
}
