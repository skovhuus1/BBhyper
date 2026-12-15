package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) previewVMImport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	var input struct {
		Name     string `json:"name"`
		ExportID string `json:"exportId"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || (input.Name == "") == (input.ExportID == "") {
		replyVMImportError(w, jobs.ErrInvalid)
		return
	}
	query := agent.DiskImportQuery{Name: input.Name}
	previewHost := host
	if input.ExportID != "" {
		source, err := s.jobs.VMImportExport(r.Context(), user, host, input.ExportID)
		if err != nil {
			replyVMImportError(w, err)
			return
		}
		query.Name, query.Export = source.ID+".ova", source
		if source.HostID != "" {
			previewHost = source.HostID
			query.Export.HostID = ""
		}
	} else if compute.DiskImportSourceFormat(input.Name) == "" {
		replyVMImportError(w, jobs.ErrInvalid)
		return
	}
	source, err := s.inventory.PreviewDiskImport(r.Context(), user, previewHost, query)
	if err != nil {
		replyVMImportError(w, err)
		return
	}
	if previewHost != host {
		source.Export.HostID = previewHost
	}
	writeJSON(w, http.StatusOK, source)
}

func (s *Server) submitVMImport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		compute.VMImportSpec
	}
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	job, err := s.jobs.SubmitVMImport(r.Context(), user, r.PathValue("id"), input.ID, input.VMImportSpec)
	if err != nil {
		replyVMImportError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeVMImport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	err := s.jobs.ResumeVMImport(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrVMImportExportPermission), errors.Is(err, jobs.ErrVMRecoveryPermission):
		replyVMImportError(w, err)
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The VM import job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_import_resume_unavailable", "The VM import is not awaiting recovery.")
	case err != nil:
		s.internalError(w, "resume VM import", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func replyVMImportError(w http.ResponseWriter, err error) {
	if addressError(w, err) {
		return
	}
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrVMImportExportPermission), errors.Is(err, jobs.ErrVMRecoveryPermission):
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_import", "Check the selected disk and VM settings.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_import_conflict", "The import identifier is already in use.")
	case errors.As(err, &failure):
		switch failure.Code {
		case "host_not_found", "vm_import_source":
			writeError(w, http.StatusNotFound, failure.Code, "The selected host or disk was not found.")
		case "invalid_vm_import", "vm_import_format":
			writeError(w, http.StatusBadRequest, failure.Code, "Use a supported disk image or VM export on the selected host.")
		case "vm_import_package", "vm_import_checksum":
			writeError(w, http.StatusUnprocessableEntity, failure.Code, "Check the export descriptor, disk and manifest.")
		case "vm_import_unavailable", "vm_import_datastore_unavailable", "vm_import_changed", "vm_import_conflict", "vm_firmware_unavailable",
			"vm_modern_cpu_unavailable", "port_group_plan_changed", "vm_network_missing", "vm_network_unavailable", "vm_nic_model_unavailable":
			writeError(w, http.StatusConflict, failure.Code, "The host cannot use the selected import configuration.")
		case "host_busy":
			writeError(w, http.StatusServiceUnavailable, failure.Code, "The selected host is busy.")
		default:
			writeError(w, http.StatusServiceUnavailable, "host_unavailable", "The host could not check the disk.")
		}
	default:
		writeError(w, http.StatusServiceUnavailable, "host_unavailable", "The operation could not be completed.")
	}
}
