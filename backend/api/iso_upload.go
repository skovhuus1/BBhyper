package api

import (
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/media"
)

func (s *Server) uploadOwner(w http.ResponseWriter, r *http.Request) (media.UploadOwner, bool) {
	user, ok := s.authorize(w, r, "media.import")
	if !ok {
		return media.UploadOwner{}, false
	}
	if !agent.ValidID(r.PathValue("id")) || !agent.ValidID(r.PathValue("upload")) {
		writeError(w, http.StatusBadRequest, "invalid_iso_upload", "The upload and host identifiers must be valid.")
		return media.UploadOwner{}, false
	}
	return media.UploadOwner{Organization: user.OrganizationID, User: user.ID}, true
}

func (s *Server) manageISOUpload(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.uploadOwner(w, r)
	if !ok {
		return
	}
	var input media.UploadRequest
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_iso_upload", "Check the ISO filename, size and optional SHA-256.")
		return
	}
	if input.Action == "finish" {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(media.UploadTimeout + 35*time.Second))
	}
	result, err := s.inventory.ManageISOUpload(r.Context(), owner, r.PathValue("id"), r.PathValue("upload"), input)
	replyISOUpload(w, result, err)
}

func (s *Server) appendISOUpload(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.uploadOwner(w, r)
	if !ok {
		return
	}
	storageID := r.Header.Get(media.UploadStorageHeader)
	if storageID != "" && !agent.ValidID(storageID) {
		replyISOUpload(w, media.UploadStatus{}, media.Error{Code: "invalid_iso_upload"})
		return
	}
	select {
	case s.isoUploadSlots <- struct{}{}:
		defer func() { <-s.isoUploadSlots }()
	default:
		replyISOUpload(w, media.UploadStatus{}, media.Error{Code: "host_busy"})
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(45 * time.Second))
	_ = controller.SetWriteDeadline(time.Now().Add(90 * time.Second))
	offset, data, err := media.ReadUploadChunk(w, r)
	if err != nil {
		replyISOUpload(w, media.UploadStatus{}, err)
		return
	}
	result, err := s.inventory.AppendISOUploadAt(r.Context(), owner, r.PathValue("id"), r.PathValue("upload"), storageID, offset, data)
	replyISOUpload(w, result, err)
}

func replyISOUpload(w http.ResponseWriter, result media.UploadStatus, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var failure agent.VMError
	var code media.Error
	switch {
	case errors.As(err, &failure):
		code.Code = failure.Code
	case errors.As(err, &code):
	default:
		code.Code = "iso_transfer_interrupted"
	}
	writeError(w, code.UploadHTTPStatus(), code.Code, "The ISO upload could not advance.")
}
