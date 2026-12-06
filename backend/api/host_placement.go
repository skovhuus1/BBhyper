package api

import (
	"errors"
	"net/http"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/cluster-engine"
)

func (s *Server) hostPlacement(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host_placement", "Provide a valid host identifier.")
		return
	}
	var change *cluster.HostPlacementChange
	if r.Method == http.MethodPut {
		var input cluster.HostPlacementChange
		if !decodeBody(w, r, &input, 4096) {
			return
		}
		if !input.Valid() {
			writeError(w, http.StatusBadRequest, "invalid_host_placement", "Provide a placement operation and the observed revision.")
			return
		}
		change = &input
	}
	state, err := s.inventory.HostPlacement(r.Context(), user.OrganizationID, hostID, change)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, rpctypes.ErrPermissionDenied):
		writeError(w, http.StatusConflict, "host_placement_quorum_role", "The quorum role must permit host placement changes.")
	case errors.Is(err, cluster.ErrHostPlacementChanged):
		writeError(w, http.StatusConflict, "host_placement_changed", "Reload the host placement setting before changing it.")
	case errors.Is(err, cluster.ErrHostPlacementUnconfirmed):
		writeError(w, http.StatusConflict, "host_placement_unconfirmed", "Quorum must confirm the host's current boot.")
	case errors.Is(err, cluster.ErrLiveMigrationAuthority), errors.Is(err, cluster.ErrConsensusUnavailable):
		writeError(w, http.StatusServiceUnavailable, "host_placement_unavailable", "Host placement requires cluster quorum.")
	case err != nil:
		s.internalError(w, "read or update host placement", err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, state)
	}
}
