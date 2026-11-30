package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/catalog"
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
	s.replyISOJobs(w, data, err)
}

func (s *Server) listOSCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "inventory.read"); !ok {
		return
	}
	data, err := s.osCatalog.List(r.Context())
	if err != nil {
		s.internalError(w, "read OS catalog", err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) submitCatalogISOs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.import")
	if !ok {
		return
	}
	var input struct {
		Items []struct {
			ID      string `json:"id"`
			ImageID string `json:"imageId"`
		} `json:"items"`
		MiBPerSecond int64 `json:"mibPerSecond,omitempty"`
	}
	if !decodeBody(w, r, &input, 8192) {
		return
	}
	if len(input.Items) == 0 || len(input.Items) > 30 {
		s.replyISOJobs(w, nil, jobs.ErrInvalid)
		return
	}
	ids := make([]string, 0, len(input.Items))
	for _, item := range input.Items {
		if !media.ValidChecksum(item.ImageID) {
			s.replyISOJobs(w, nil, jobs.ErrInvalid)
			return
		}
		ids = append(ids, item.ImageID)
	}
	images, err := s.osCatalog.Resolve(r.Context(), ids)
	if errors.Is(err, catalog.ErrImageNotFound) {
		writeError(w, http.StatusNotFound, "catalog_image_missing", "The requested verified catalog image was not found.")
		return
	}
	if err != nil {
		s.internalError(w, "resolve an OS catalog image", err)
		return
	}
	items := make([]jobs.ISOInput, 0, len(ids))
	for _, item := range input.Items {
		image := images[item.ImageID]
		items = append(items, catalogISO(item.ID, image, input.MiBPerSecond, false))
	}
	data, err := s.jobs.SubmitISOs(r.Context(), user, r.PathValue("id"), items)
	s.replyISOJobs(w, data, err)
}

func catalogISO(id string, image catalog.Image, rate int64, temporary bool) jobs.ISOInput {
	return jobs.ISOInput{
		ID: id, Request: media.Request{URL: image.URL, Name: image.Filename, SHA256: image.SHA256, MiBPerSecond: rate, Temporary: temporary},
		Catalog: &jobs.CatalogOrigin{ID: image.ID, Product: image.Product, Version: image.Version, Signer: image.Signer},
	}
}

func (s *Server) replyISOJobs(w http.ResponseWriter, data []jobs.Job, err error) {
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
