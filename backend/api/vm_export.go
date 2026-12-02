package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) submitVMExport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ExportVMPermission)
	if !ok {
		return
	}
	var input struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitVMExport(r.Context(), user, r.PathValue("id"), input.ID,
		compute.VMExportSpec{VMID: r.PathValue("vm"), Revision: input.Revision})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_export", "Provide the VM configuration revision.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_export_unavailable", "The host cannot export this VM.")
	case err != nil:
		s.internalError(w, "queue VM export", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeVMExport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ExportVMPermission)
	if !ok {
		return
	}
	switch err := s.jobs.ResumeVMExport(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The VM export job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_export_resume_unavailable", "The export is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM export", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) downloadVMExport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ExportVMPermission)
	if !ok {
		return
	}
	id := r.PathValue("id")
	job, err := s.jobs.Get(r.Context(), user.OrganizationID, id)
	if errors.Is(err, jobs.ErrNotFound) || (err == nil && (job.Kind != jobs.ExportVM || job.Status != "completed")) {
		writeError(w, http.StatusNotFound, "vm_export_missing", "The export archive is unavailable.")
		return
	}
	if err != nil {
		s.internalError(w, "find VM export", err)
		return
	}
	var artifact compute.VMExportArtifact
	if err := json.Unmarshal(job.Result, &artifact); err != nil || !artifact.Valid() {
		writeError(w, http.StatusConflict, "vm_export_missing", "The export receipt is unavailable.")
		return
	}
	if strings.Contains(r.Header.Get("Range"), ",") {
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "vm_export_range", "Request one byte range at a time.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), agent.VMExportDownloadTimeout)
	defer cancel()
	response, err := s.inventory.VMExportDownload(r.WithContext(ctx), user.OrganizationID, job.HostID, id, artifact)
	if err != nil {
		var failure *agent.HTTPError
		if errors.As(err, &failure) && failure.Status == http.StatusNotFound {
			writeError(w, http.StatusGone, "vm_export_missing", "The archive is no longer available on its host.")
		} else {
			writeError(w, http.StatusServiceUnavailable, "vm_export_unavailable", "The archive could not be opened on its host.")
		}
		return
	}
	defer response.Body.Close()
	for _, field := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag"} {
		if value := response.Header.Get(field); value != "" {
			w.Header().Set(field, value)
		}
	}
	w.Header().Set("X-Accel-Buffering", "no")
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
		w.Header().Set("Content-Disposition", `attachment; filename="BBHyper-`+id+`.ova"`)
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(agent.VMExportDownloadTimeout))
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodGet && response.StatusCode != http.StatusNotModified {
		_, _ = io.Copy(w, response.Body)
	}
}
