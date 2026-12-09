package api

import (
	"errors"
	"net/http"
	"net/netip"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/network-engine"
)

func (s *Server) getSharedLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		s.sharedLANError(w, agent.VMError{Code: "invalid_shared_lan"})
		return
	}
	result, err := s.inventory.SharedLANStatus(r.Context(), user.OrganizationID, host)
	if err != nil {
		s.sharedLANError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) previewSharedLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	var request struct {
		VLAN uint16 `json:"vlan"`
	}
	if !decodeBody(w, r, &request, 1024) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || request.VLAN < 2 || request.VLAN > network.MaxVLAN {
		s.sharedLANError(w, agent.VMError{Code: "invalid_shared_lan"})
		return
	}
	result, err := s.inventory.PreviewSharedLAN(r.Context(), user.OrganizationID, host, request.VLAN)
	if err != nil {
		s.sharedLANError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) changeSharedLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "connections.manage")
	if !ok {
		return
	}
	var request inventory.SharedLANCommand
	if !decodeBody(w, r, &request, 2048) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !request.Valid() {
		s.sharedLANError(w, agent.VMError{Code: "invalid_shared_lan"})
		return
	}
	if request.Action == "confirm" {
		request.PanelPeer = sharedLANBrowserPeer(r)
	}
	// Applying or restoring the host network can take longer than a usual API
	// request. The host can complete the operation even if this session drops.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(110 * time.Second))
	result, err := s.inventory.ChangeSharedLAN(r.Context(), user, host, request)
	if err != nil {
		s.sharedLANError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func sharedLANBrowserPeer(r *http.Request) netip.Addr {
	from, _ := netip.ParseAddrPort(r.RemoteAddr)
	peer := from.Addr().Unmap()
	if peer.IsLoopback() {
		// The native HTTPS proxy overwrites both headers before proxying to
		// the management API, which only listens on loopback.
		forwarded := r.Header.Values("X-Forwarded-For")
		if len(forwarded) != 1 || r.Header.Get("X-Forwarded-Proto") != "https" {
			return netip.Addr{}
		}
		peer, _ = netip.ParseAddr(forwarded[0])
		peer = peer.Unmap()
	} else if r.TLS == nil {
		return netip.Addr{}
	}
	if !peer.IsGlobalUnicast() || peer.Zone() != "" {
		return netip.Addr{}
	}
	return peer
}

func (s *Server) sharedLANError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case errors.Is(err, inventory.ErrSharedLANAudit):
		s.internalError(w, "record shared LAN change", err)
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "shared_lan_unavailable", "This host does not offer shared LAN management.")
	case errors.As(err, &failure):
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
		case "invalid_shared_lan":
			writeError(w, http.StatusBadRequest, failure.Code, "Select a valid shared LAN operation and port group.")
		case "shared_lan_profile_unsupported", "shared_lan_network_service", "shared_lan_management_route",
			"shared_lan_management_address", "shared_lan_port_group", "shared_lan_path_unverified",
			"uplink_changed", "uplink_protected", "uplink_default_in_use", "uplink_vlan_in_use", "uplink_unsupported":
			writeError(w, http.StatusConflict, failure.Code, "The host could not safely complete the shared LAN operation.")
		case "shared_lan_observe_status", "host_busy", "host_unavailable":
			writeError(w, http.StatusServiceUnavailable, failure.Code, "Check the latest shared LAN status on the host.")
		default:
			writeError(w, http.StatusBadGateway, "shared_lan_status_unavailable", "The host could not report its shared LAN status.")
		}
	default:
		writeError(w, http.StatusBadGateway, "shared_lan_status_unavailable", "The host could not report its shared LAN status.")
	}
}
