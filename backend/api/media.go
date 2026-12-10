package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/catalog"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (s *Server) browseISO(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	if !user.Can("vms.create") && !user.Can("media.delete") && !user.Can("media.import") {
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return
	}
	var input compute.ISOLibraryRequest
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "iso_library_invalid", "Choose a registered store or enter a valid absolute ISO path.")
		return
	}
	result, err := s.inventory.BrowseISO(r.Context(), user.OrganizationID, id, input)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	replyISOLibraryError(w, err)
}

func (s *Server) listHiddenISOs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.delete")
	if !ok {
		return
	}
	page, err := s.inventory.ListHiddenISOs(r.Context(), user.OrganizationID, r.PathValue("id"), r.URL.Query().Get("after"))
	if err != nil {
		replyISOLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) setExternalISOHidden(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.delete")
	if !ok {
		return
	}
	var input struct {
		Hidden *bool                 `json:"hidden"`
		Files  []compute.ExternalISO `json:"files"`
	}
	if !decodeBody(w, r, &input, 256*1024) {
		return
	}
	if input.Hidden == nil {
		replyISOLibraryError(w, agent.VMError{Code: "iso_external_selection"})
		return
	}
	const timeout = 30 * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 5*time.Second))
	changed, err := s.inventory.SetExternalISOHidden(ctx, user, r.PathValue("id"), input.Files, *input.Hidden)
	if err != nil {
		replyISOLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"changed": changed})
}

func (s *Server) submitDeleteISOs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.delete")
	if !ok {
		return
	}
	var input struct {
		Confirmed bool                  `json:"confirmed"`
		Items     []jobs.ISODeleteInput `json:"items"`
	}
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	if !input.Confirmed {
		writeError(w, http.StatusBadRequest, "iso_delete_confirmation", "Confirm the permanent removal of the selected library files.")
		return
	}
	result, err := s.jobs.SubmitDeleteISOs(r.Context(), user, r.PathValue("id"), input.Items)
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "iso_library_invalid", "Select distinct files and revisions in the managed ISO library.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "iso_conflict", "An operation identifier is already in use.")
	case errors.As(err, &failure) && failure.Code == "iso_delete_unavailable":
		writeError(w, http.StatusConflict, failure.Code, "The host does not support ISO library removal.")
	case err != nil:
		s.internalError(w, "queue ISO library removal", err)
	default:
		writeJSON(w, http.StatusAccepted, result)
	}
}

func (s *Server) resumeDeleteISO(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.delete")
	if !ok {
		return
	}
	err := s.jobs.ResumeDeleteISO(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The deletion job was not found.")
	case errors.Is(err, jobs.ErrISODeleteResume):
		writeError(w, http.StatusConflict, "iso_delete_resume", "The deletion job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume ISO library removal", err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

func (s *Server) resolveSharedISO(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	var input struct {
		SourceHostID string              `json:"sourceHostId"`
		Source       compute.ExternalISO `json:"source"`
	}
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) || !agent.ValidID(input.SourceHostID) || id == input.SourceHostID || !input.Source.Valid() {
		writeError(w, http.StatusBadRequest, "iso_library_invalid", "Choose an ISO from a shared store on another host.")
		return
	}
	deadline := 2*compute.ISOShareTimeout + 35*time.Second
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deadline + 5*time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), deadline)
	defer cancel()
	result, err := s.inventory.ResolveSharedISO(ctx, user.OrganizationID, id, input.SourceHostID, input.Source)
	if err != nil {
		replyISOLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func replyISOLibraryError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found", "vm_iso_missing":
			writeError(w, http.StatusNotFound, failure.Code, "The host or ISO entry is unavailable.")
		case "iso_library_invalid", "vm_iso_format":
			writeError(w, http.StatusBadRequest, failure.Code, "Choose an ISO file in an authorized store.")
		case "iso_external_selection":
			writeError(w, http.StatusBadRequest, failure.Code, "Select distinct external ISO revisions.")
		case "iso_store_unavailable", "vm_iso_changed":
			writeError(w, http.StatusConflict, failure.Code, "The selected ISO or store has changed.")
		case "iso_library_hidden":
			writeError(w, http.StatusConflict, failure.Code, "The selected ISO is hidden from the library.")
		case "iso_share_unavailable", "iso_share_mismatch":
			writeError(w, http.StatusConflict, failure.Code, "The destination cannot use this ISO from the shared store.")
		default:
			writeError(w, http.StatusServiceUnavailable, "host_unavailable", "The host could not read the ISO library.")
		}
		return
	}
	writeError(w, http.StatusServiceUnavailable, "host_unavailable", "The host could not read the ISO library.")
}

func (s *Server) submitISOs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.import")
	if !ok {
		return
	}
	var input struct {
		Items []jobs.ISOInput `json:"items"`
	}
	if !decodeBody(w, r, &input, 512*1024) {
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
		MiBPerSecond int64  `json:"mibPerSecond,omitempty"`
		StorageID    string `json:"storageId,omitempty"`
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
		request := catalogISO(item.ID, image, input.MiBPerSecond, false)
		request.StorageID = input.StorageID
		items = append(items, request)
	}
	data, err := s.jobs.SubmitISOs(r.Context(), user, r.PathValue("id"), items)
	s.replyISOJobs(w, data, err)
}

func catalogISO(id string, image catalog.Image, rate int64, temporary bool) jobs.ISOInput {
	return jobs.ISOInput{
		ID: id, Request: media.Request{URL: image.URL, Name: image.Filename, SHA256: image.SHA256, SHA512: image.SHA512,
			Signature: image.Signature, MiBPerSecond: rate, Temporary: temporary},
		Catalog: &jobs.CatalogOrigin{ID: image.ID, Product: image.Product, Version: image.Version, Signer: image.Signer, SignatureOnHost: image.SignatureOnHost},
	}
}

func (s *Server) submitWindowsISO(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "media.import")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		catalog.WindowsSelection
		StorageID string `json:"storageId,omitempty"`
	}
	if !decodeBody(w, r, &input, 8192) {
		return
	}
	offer, request, err := s.osCatalog.PrepareWindows(r.Context(), input.WindowsSelection)
	if errors.Is(err, catalog.ErrImageNotFound) {
		writeError(w, http.StatusNotFound, "windows_offer_missing", "The Microsoft media selection was not found.")
		return
	}
	if err != nil {
		s.replyISOJobs(w, nil, err)
		return
	}
	item := jobs.ISOInput{
		ID: input.ID, Request: request,
		Catalog: &jobs.CatalogOrigin{ID: offer.ID, Product: offer.Product, Version: offer.Version, Microsoft: true},
	}
	item.StorageID = input.StorageID
	response, err := s.jobs.SubmitISOs(r.Context(), user, r.PathValue("id"), []jobs.ISOInput{item})
	s.replyISOJobs(w, response, err)
}

func (s *Server) replyISOJobs(w http.ResponseWriter, data []jobs.Job, err error) {
	var invalid media.Error
	switch {
	case errors.As(err, &invalid):
		replyISOInputError(w, invalid)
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

func replyISOInputError(w http.ResponseWriter, err media.Error) {
	switch err.Code {
	case "iso_storage_unavailable":
		writeError(w, http.StatusConflict, err.Code, "The selected ISO datastore is unavailable on the destination host.")
	case "iso_url_unavailable":
		writeError(w, http.StatusConflict, err.Code, "The host does not support this URL import.")
	case "iso_sha512_unavailable":
		writeError(w, http.StatusConflict, err.Code, "The host does not support SHA-512 ISO verification.")
	case "iso_signature_unavailable":
		writeError(w, http.StatusConflict, err.Code, "The host does not support publisher signature verification.")
	case "windows_download_link", "windows_download_language":
		writeError(w, http.StatusBadRequest, err.Code, "Check the selected edition, language and official Microsoft ISO link.")
	case "windows_download_unavailable":
		writeError(w, http.StatusBadGateway, err.Code, "The official Microsoft ISO link is temporarily unavailable.")
	case "invalid_iso_auth":
		writeError(w, http.StatusBadRequest, err.Code, "Check the ISO source credentials.")
	default:
		writeError(w, http.StatusBadRequest, err.Code, "Check the ISO filename, HTTPS source and SHA256.")
	}
}
