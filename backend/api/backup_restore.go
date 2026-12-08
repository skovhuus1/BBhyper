package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

func (s *Server) resumeBackupReplacement(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	switch err := s.jobs.ResumeBackupReplacement(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "backup_restore_replacement_permission", "Replacing an existing VM requires permission to delete its disks.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "backup_restore_not_found", "The restore job was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_restore_conflict", "This restore job is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume backup replacement", err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
	}
}

func (s *Server) getBackupRestoreTarget(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) {
		writeError(w, http.StatusBadRequest, "invalid_backup_restore", "Provide a valid restore host.")
		return
	}
	target, err := s.inventory.BackupRestoreTarget(r.Context(), user.OrganizationID, host, user.Can(jobs.DeleteDiskPermission))
	if errors.Is(err, inventory.ErrNotFound) {
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	} else if err != nil {
		s.internalError(w, "read backup restore target", err)
	} else {
		writeJSON(w, http.StatusOK, target)
	}
}

func (s *Server) getBackupRestoreHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, backupReadPermission)
	if !ok {
		return
	}
	result, err := s.jobs.BackupRestoreHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("repository"), r.PathValue("point"))
	if errors.Is(err, jobs.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "invalid_backup_restore", "Provide valid backup restore identifiers.")
	} else if err != nil {
		s.internalError(w, "read backup restore history", err)
	} else {
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) submitBackupRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.RestoreBackupPermission)
	if !ok {
		return
	}
	var input struct {
		ID                 string                    `json:"id"`
		ManifestSHA256     string                    `json:"manifestSha256"`
		Offsite            bool                      `json:"offsite,omitempty"`
		Name               string                    `json:"name,omitempty"`
		NetworkVLAN        uint16                    `json:"networkVlan,omitempty"`
		NetworkGeneration  string                    `json:"networkGeneration,omitempty"`
		AdditionalNetworks network.VMNetworkMappings `json:"additionalNetworks,omitempty"`
		ZFSPoolGUID        string                    `json:"zfsPoolGuid,omitempty"`
		DataStorageID      string                    `json:"dataStorageId,omitempty"`
		VMID               string                    `json:"replaceVmId,omitempty"`
		ReplaceRevision    string                    `json:"replaceRevision,omitempty"`
		ConfirmName        string                    `json:"confirmName,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitBackupRestore(r.Context(), user, r.PathValue("id"), input.ID, backup.RestoreRequest{
		VerificationRequest: backup.VerificationRequest{RepositoryID: r.PathValue("repository"), PointID: r.PathValue("point"), ManifestSHA256: input.ManifestSHA256, Offsite: input.Offsite},
		Name:                input.Name, NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, AdditionalNetworks: input.AdditionalNetworks,
		ZFSPoolGUID: input.ZFSPoolGUID, DataStorageID: input.DataStorageID,
		VMID: input.VMID, ReplaceRevision: input.ReplaceRevision, ConfirmName: input.ConfirmName,
	})
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_backup_restore", "Provide a recovery point, manifest digest and valid destination configuration.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The BBHyper host was not found.")
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "backup_restore_replacement_permission", "Replacing an existing VM requires permission to delete its disks.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "backup_restore_unavailable", "This host cannot restore backups.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "backup_restore_conflict", "This VM identifier or restore job identifier is already in use.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The selected restore destination is unavailable or has changed.")
	case err != nil:
		s.internalError(w, "queue backup restore", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
