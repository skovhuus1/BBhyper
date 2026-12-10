package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) getVMBackupTracking(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		writeError(w, http.StatusBadRequest, "invalid_vm", "Provide a valid host and VM identifier.")
		return
	}
	report, err := s.inventory.VMBackupTracking(r.Context(), user.OrganizationID, host, vm)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, report)
	case errors.As(err, &failure) && (failure.Code == "host_not_found" || failure.Code == "vm_not_found"):
		writeError(w, http.StatusNotFound, failure.Code, "The selected host or VM was not found.")
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "vm_backup_tracking_unsupported", "The host does not provide backup tracking status.")
	default:
		writeError(w, http.StatusBadGateway, "vm_backup_tracking_unavailable", "The host could not check backup tracking.")
	}
}

func (s *Server) resetVMBackupTracking(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.CreateBackupPermission)
	if !ok {
		return
	}
	host, vm := r.PathValue("id"), r.PathValue("vm")
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		writeError(w, http.StatusBadRequest, "invalid_vm", "Provide a valid host and VM identifier.")
		return
	}
	var command compute.BackupTrackingReset
	if !decodeBody(w, r, &command, 1024) {
		return
	}
	if !command.Valid(vm) {
		writeError(w, http.StatusBadRequest, "invalid_vm_backup_tracking_reset", "Confirm the reset and provide the current tracking revision.")
		return
	}
	report, err := s.inventory.ResetVMBackupTracking(r.Context(), user, host, vm, command)
	var failure agent.VMError
	var response *agent.HTTPError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, report)
	case errors.Is(err, inventory.ErrBackupTrackingAudit):
		s.internalError(w, "record backup tracking reset", err)
	case errors.As(err, &failure):
		switch failure.Code {
		case "host_not_found", "vm_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The selected host or VM was not found.")
		case "vm_backup_tracking_changed":
			writeError(w, http.StatusConflict, failure.Code, "Backup tracking changed. Review the current state before resetting it.")
		case "vm_backup_tracking_unsupported":
			writeError(w, http.StatusNotImplemented, failure.Code, "The selected disk does not support a backup tracking reset.")
		case "vm_backup_tracking_busy", "host_busy":
			writeError(w, http.StatusConflict, failure.Code, "The VM or host currently has another operation in progress.")
		default:
			writeError(w, http.StatusBadGateway, "vm_backup_tracking_unavailable", "The host could not confirm the backup tracking reset.")
		}
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		writeError(w, http.StatusNotImplemented, "vm_backup_tracking_unsupported", "The host does not provide backup tracking reset.")
	default:
		writeError(w, http.StatusBadGateway, "vm_backup_tracking_unavailable", "The host could not confirm the backup tracking reset.")
	}
}
