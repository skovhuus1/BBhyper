package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
)

func (s *Server) getLiveMigrationDestinations(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		writeError(w, http.StatusBadRequest, "invalid_live_migration", "Provide a valid source host and VM identifier.")
		return
	}
	result, err := s.inventory.LiveMigrationDestinations(r.Context(), user.OrganizationID, host, vm)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found on the source host.")
	case err != nil:
		s.log.Error("read live migration destinations", "error", err)
		writeError(w, http.StatusInternalServerError, "live_migration_lookup_failed", "The migration destinations could not be read.")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) inspectLiveMigrationDestination(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	host, vm, target := r.PathValue("id"), r.PathValue("vm"), r.PathValue("target")
	if !agent.ValidID(host) || !agent.ValidID(vm) || !agent.ValidID(target) || host == target {
		writeError(w, http.StatusBadRequest, "invalid_live_migration", "Provide a valid VM and different source and destination hosts.")
		return
	}
	result, err := s.inventory.InspectLiveMigrationDestination(r.Context(), user.OrganizationID, host, vm, target)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "live_migration_destination_not_found", "The source VM or destination host was not found.")
	case err != nil:
		s.log.Error("inspect VM migration destination", "error", err)
		writeError(w, http.StatusInternalServerError, "live_migration_lookup_failed", "The migration destination could not be inspected.")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, result)
	}
}
