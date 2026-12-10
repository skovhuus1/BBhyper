package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) submitVMStorageMove(w http.ResponseWriter, r *http.Request) {
	s.submitStorageMove(w, r, false, jobs.MoveVMStoragePermission)
}

func (s *Server) submitLiveVMStorageMove(w http.ResponseWriter, r *http.Request) {
	s.submitStorageMove(w, r, true, jobs.LiveVMStoragePermission)
}

func (s *Server) submitStorageMove(w http.ResponseWriter, r *http.Request, live bool, permission string) {
	user, ok := s.authorize(w, r, permission)
	if !ok {
		return
	}
	var input struct {
		ID                   string `json:"id"`
		Revision             string `json:"revision"`
		DestinationPoolGUID  string `json:"destinationPoolGuid,omitempty"`
		DestinationStorageID string `json:"destinationStorageId,omitempty"`
		DataDiskID           string `json:"dataDiskId,omitempty"`
		FileSource           bool   `json:"fileSource,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitVMStorageMove(r.Context(), user, r.PathValue("id"), input.ID, jobs.VMStorageMoveRequest{
		VMID: r.PathValue("vm"), Revision: input.Revision, DestinationPoolGUID: input.DestinationPoolGUID, Live: live,
		DestinationStorageID: input.DestinationStorageID, DataDiskID: input.DataDiskID, FileSource: input.FileSource,
	})
	var vmError agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_storage_move", "Provide a valid VM revision and a different compatible destination.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_storage_move_unavailable", "The host cannot move this VM's system disk.")
	case errors.As(err, &vmError):
		writeError(w, http.StatusConflict, vmError.Code, "The current VM or storage configuration blocks the move.")
	case err != nil:
		s.internalError(w, "queue VM storage move", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeVMStorageMove(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.MoveVMStoragePermission)
	if !ok {
		return
	}
	s.storageMoveResumeResponse(w, s.jobs.ResumeVMStorageMove(r.Context(), user, r.PathValue("id")))
}

func (s *Server) resumeLiveVMStorageMove(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.LiveVMStoragePermission)
	if !ok {
		return
	}
	s.storageMoveResumeResponse(w, s.jobs.ResumeLiveVMStorageMove(r.Context(), user, r.PathValue("id")))
}

func (s *Server) storageMoveResumeResponse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The storage move was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_storage_move_resume_unavailable", "The storage move is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM storage move", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) cancelLiveVMStorageMove(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.LiveVMStoragePermission)
	if !ok {
		return
	}
	switch err := s.jobs.CancelLiveVMStorageMove(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The live storage move was not found.")
	case errors.Is(err, jobs.ErrStorageMoveCannotCancel):
		writeError(w, http.StatusConflict, "vm_storage_live_cancel_unavailable", "The live storage move can no longer be canceled.")
	case err != nil:
		s.internalError(w, "cancel live VM storage move", err)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}
