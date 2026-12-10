package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) getLocalReplicationHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicateLocalDiskPermission)
	if !ok {
		return
	}
	history, err := s.jobs.LocalReplicationHistory(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("vm"))
	if errors.Is(err, jobs.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "invalid_vm_replication", "Provide a host and VM identifier.")
	} else if err != nil {
		s.internalError(w, "read local replication history", err)
	} else {
		writeJSON(w, http.StatusOK, history)
	}
}

func (s *Server) submitLocalReplication(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicateLocalDiskPermission)
	if !ok {
		return
	}
	var body struct {
		ID                  string `json:"id"`
		Revision            string `json:"revision"`
		DestinationPoolGUID string `json:"destinationPoolGuid"`
		DestinationStoreID  string `json:"destinationStoreId"`
		NewReplica          bool   `json:"newReplica,omitempty"`
		Live                bool   `json:"live,omitempty"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	job, err := s.jobs.SubmitLocalReplication(r.Context(), user, r.PathValue("id"), body.ID, jobs.LocalReplicationRequest{
		VMID: r.PathValue("vm"), Revision: body.Revision, DestinationPoolGUID: body.DestinationPoolGUID,
		DestinationStoreID: body.DestinationStoreID, NewReplica: body.NewReplica, Live: body.Live,
	})
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_replication", "Provide a valid VM revision and one replication destination.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found on this host.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, compute.LocalReplicationUnavailable, "This host cannot replicate this VM disk.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, compute.LocalReplicationConflict, "The replication identifier is already in use.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The host or VM is not ready for replication.")
	case err != nil:
		s.internalError(w, "queue local replication", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumeLocalReplication(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicateLocalDiskPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumeLocalReplication(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The replication job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_replication_resume_unavailable", "This replication is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume local replication", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
