package api

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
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

func (s *Server) getPhysicalDisks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "hardware.disks.read")
	if !ok {
		return
	}
	disks, err := s.inventory.PhysicalDisks(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read physical disk inventory", err)
		return
	}
	writeJSON(w, http.StatusOK, disks)
}

func (s *Server) registerHost(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) refreshHost(w http.ResponseWriter, r *http.Request) {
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
	var status *agent.HTTPError
	var certificate *tls.CertificateVerificationError
	switch {
	case errors.Is(err, inventory.ErrInput), errors.Is(err, agent.ErrConfiguration):
		writeError(w, http.StatusBadRequest, "invalid_host", "Check the host name, HTTPS address, BBhyper token and TLS certificate.")
	case errors.Is(err, inventory.ErrExists):
		writeError(w, http.StatusConflict, "host_exists", "This BBhyper host is already registered.")
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBhyper host was not found.")
	case errors.Is(err, inventory.ErrIdentity):
		writeError(w, http.StatusBadGateway, "host_identity", "The agent reported an unexpected host identity.")
	case errors.As(err, &certificate):
		writeError(w, http.StatusBadGateway, "host_tls", "The agent certificate could not be verified for the supplied address.")
	case errors.As(err, &status) && (status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden):
		writeError(w, http.StatusBadGateway, "host_token", "The agent rejected the BBhyper token.")
	case errors.Is(err, agent.ErrProtocol):
		writeError(w, http.StatusBadGateway, "host_protocol", "The agent returned an unsupported inventory response.")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "host_timeout", "The host inventory request timed out.")
	case errors.As(err, &remote):
		writeError(w, http.StatusBadGateway, "host_unavailable", "The BBhyper agent could not retrieve the host inventory.")
	default:
		s.internalError(w, "update host inventory", err)
	}
}
