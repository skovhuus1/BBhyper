package api

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"

	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/providers"
)

func (s *Server) getInventory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	data, err := s.inventory.List(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read inventory", err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) registerProvider(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	var input inventory.RegisterInput
	if !decodeBody(w, r, &input, 96*1024) {
		return
	}
	id, err := s.inventory.Register(r.Context(), user, input)
	if err != nil {
		s.inventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) refreshProvider(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	if err := s.inventory.Refresh(r.Context(), user, r.PathValue("id")); err != nil {
		s.inventoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) inventoryError(w http.ResponseWriter, err error) {
	var remote *inventory.RemoteError
	var status *providers.HTTPError
	var certificate *tls.CertificateVerificationError
	switch {
	case errors.Is(err, inventory.ErrInput), errors.Is(err, providers.ErrConfiguration):
		writeError(w, http.StatusBadRequest, "invalid_provider", "Check the provider type, HTTPS address, API token and optional TLS CA.")
	case errors.Is(err, inventory.ErrExists):
		writeError(w, http.StatusConflict, "provider_exists", "This provider is already registered.")
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "provider_not_found", "The provider connection was not found.")
	case errors.As(err, &certificate):
		writeError(w, http.StatusBadGateway, "provider_tls", "The provider certificate could not be verified for the supplied address.")
	case errors.As(err, &status) && (status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden):
		writeError(w, http.StatusBadGateway, "provider_permissions", "The provider rejected the API token or its permissions.")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "provider_timeout", "Discovery timed out.")
	case errors.As(err, &remote):
		writeError(w, http.StatusBadGateway, "provider_unavailable", "The provider discovery request did not succeed.")
	default:
		s.internalError(w, "update provider inventory", err)
	}
}
