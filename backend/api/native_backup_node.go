package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) configureNativeBackupNode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	input := backup.NativeBackupNodeCommand{Action: "status"}
	if r.Method == http.MethodPost {
		input = backup.NativeBackupNodeCommand{}
		if !decodeBody(w, r, &input, 4096) {
			return
		}
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_node_command", "Provide a valid backup node command.")
		return
	}
	state, err := s.inventory.ConfigureNativeBackupNode(r.Context(), user.OrganizationID, host, input)
	var remote *agent.HTTPError
	var failure agent.VMError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, state)
	case errors.As(err, &failure) && failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, failure.Code, "The BBHyper host was not found.")
	case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "backup_node_unsupported", "This agent version does not support the native backup node.")
	case errors.As(err, &failure) && failure.Code == "backup_node_busy":
		writeError(w, http.StatusConflict, failure.Code, "The backup node configuration is being updated.")
	case errors.As(err, &failure) && failure.Code == "backup_node_configuration_failed":
		writeError(w, http.StatusConflict, failure.Code, "The backup node could not save the requested configuration.")
	case errors.As(err, &failure) && failure.Code == "backup_node_service_failed":
		writeError(w, http.StatusServiceUnavailable, failure.Code, "The backup node could not confirm the requested service state.")
	default:
		writeError(w, http.StatusServiceUnavailable, "backup_node_unavailable", "The selected host could not complete the backup node request.")
	}
}
