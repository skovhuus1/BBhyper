package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/network-engine"
)

func (s *Server) getPortMirrors(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, inventory.PortMirrorPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		s.portMirrorError(w, agent.VMError{Code: "invalid_port_mirror"})
		return
	}
	plans, err := s.inventory.ListPortMirrors(r.Context(), actor, host)
	if err != nil {
		s.portMirrorError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, plans)
}

func (s *Server) previewPortMirror(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, inventory.PortMirrorPermission)
	if !ok {
		return
	}
	var request network.PortMirror
	if !decodeBody(w, r, &request, 2048) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !request.Valid() {
		s.portMirrorError(w, agent.VMError{Code: "invalid_port_mirror"})
		return
	}
	preview, err := s.inventory.PreviewPortMirror(r.Context(), actor, host, request)
	if err != nil {
		s.portMirrorError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) startPortMirror(w http.ResponseWriter, r *http.Request) {
	const action = "network.mirror.start"
	host := r.PathValue("id")
	actor, ok := s.authorizeWithDenial(w, r, inventory.PortMirrorPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, action, host, "denied")
	})
	if !ok {
		return
	}
	var preview inventory.PortMirrorPreview
	if !decodeBody(w, r, &preview, 8192) {
		return
	}
	if !agent.ValidID(host) || !preview.PortMirrorPlan.Valid() {
		s.portMirrorError(w, agent.VMError{Code: "invalid_port_mirror"})
		return
	}
	if err := s.inventory.ApplyPortMirror(r.Context(), actor, host, preview); err != nil {
		if errors.Is(err, inventory.ErrPortMirrorPreview) {
			s.recordAuditAttempt(r.Context(), actor, action, preview.ID, "denied")
		}
		s.portMirrorError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stopPortMirror(w http.ResponseWriter, r *http.Request) {
	host, mirror := r.PathValue("id"), r.PathValue("mirror")
	actor, ok := s.authorizeWithDenial(w, r, inventory.PortMirrorPermission, func(actor auth.User) {
		s.recordAuditAttempt(r.Context(), actor, "network.mirror.stop", mirror, "denied")
	})
	if !ok {
		return
	}
	if !agent.ValidID(host) || !agent.ValidID(mirror) {
		s.portMirrorError(w, agent.VMError{Code: "invalid_port_mirror"})
		return
	}
	if err := s.inventory.StopPortMirror(r.Context(), actor, host, mirror); err != nil {
		s.portMirrorError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) portMirrorError(w http.ResponseWriter, err error) {
	var rejected agent.VMError
	var response *agent.HTTPError
	switch {
	case errors.Is(err, inventory.ErrPortMirrorAudit):
		s.internalError(w, "record port mirror change", err)
	case errors.Is(err, inventory.ErrPortMirrorPreview):
		writeError(w, http.StatusConflict, "port_mirror_preview_required", "Confirm a current port mirror preview.")
	case errors.As(err, &rejected):
		switch rejected.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, rejected.Code, "The BBHyper host was not found.")
		case "invalid_port_mirror":
			writeError(w, http.StatusBadRequest, rejected.Code, "Select an adapter on each of two different VMs on this host.")
		case "port_mirror_adapter_unavailable", "port_mirror_changed", "port_mirror_conflict", "port_mirror_stopped":
			writeError(w, http.StatusConflict, rejected.Code, "The host could not use the selected adapters for this mirror.")
		case "host_busy":
			writeError(w, http.StatusServiceUnavailable, rejected.Code, "Another host operation is in progress.")
		default:
			writeError(w, http.StatusBadGateway, "port_mirror_unavailable", "The host could not confirm the mirroring state.")
		}
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "port_mirror_unsupported", "The host does not support port mirroring from the panel.")
	default:
		writeError(w, http.StatusBadGateway, "port_mirror_unavailable", "The host could not confirm the mirroring state.")
	}
}
