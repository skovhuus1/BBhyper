package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/compute-engine"
)

func (s *Server) hostMigrationNetwork(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.migration.manage")
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_migration_network", "Provide a valid host identifier.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		state, err := s.inventory.MigrationNetwork(r.Context(), user.OrganizationID, host)
		if err != nil {
			s.migrationNetworkError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
		return
	}
	var input struct {
		Endpoint *compute.LiveMigrationNetworkEndpoint `json:"endpoint"`
		Revision string                                `json:"revision"`
		Clear    bool                                  `json:"clear"`
	}
	if !decodeBody(w, r, &input, 2048) {
		return
	}
	if !compute.ValidMediaDigest(input.Revision) || input.Clear == (input.Endpoint != nil) ||
		(input.Endpoint != nil && !input.Endpoint.Valid()) {
		writeError(w, http.StatusBadRequest, "invalid_migration_network", "Select an observed endpoint or clear the setting.")
		return
	}
	revision, err := s.inventory.SetMigrationNetwork(r.Context(), user, host, input.Revision, input.Endpoint)
	if err != nil {
		s.migrationNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"revision": revision})
}

func (s *Server) migrationNetworkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, inventory.ErrMigrationNetworkChanged):
		writeError(w, http.StatusConflict, "migration_network_changed", "Reload the host's network setting before changing it.")
	case errors.Is(err, inventory.ErrMigrationEndpointChanged):
		writeError(w, http.StatusConflict, "migration_endpoint_changed", "The host no longer reports the selected interface and address.")
	case errors.Is(err, inventory.ErrMigrationEndpointsUnavailable):
		writeError(w, http.StatusBadGateway, "migration_endpoints_unavailable", "The host could not report its interfaces.")
	default:
		s.internalError(w, "read or update host migration network", err)
	}
}
