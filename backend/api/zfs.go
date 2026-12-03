package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/storage-engine"
)

func (s *Server) getZFSDatasets(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	hostID, poolGUID := r.PathValue("id"), r.PathValue("pool")
	if !agent.ValidID(hostID) || !storage.ValidZFSGUID(poolGUID) {
		writeError(w, http.StatusBadRequest, "invalid_zfs_pool", "Select a valid host and ZFS pool.")
		return
	}
	result, err := s.inventory.ReadZFSDatasets(r.Context(), user.OrganizationID, hostID, poolGUID)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
			return
		case "zfs_pool_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The imported ZFS pool was not found on this host.")
			return
		case "host_busy", "zfs_datasets_unavailable":
			writeError(w, http.StatusServiceUnavailable, "zfs_datasets_unavailable", "ZFS datasets could not be read.")
			return
		}
	}
	var status *agent.HTTPError
	if errors.As(err, &status) && status.Status == http.StatusNotFound {
		writeError(w, http.StatusConflict, "zfs_datasets_unsupported", "The host agent does not provide ZFS dataset inventory.")
		return
	}
	s.internalError(w, "read ZFS datasets", err)
}
