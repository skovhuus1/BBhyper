package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) getPeerReplicationPlans(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicatePeerDiskPermission)
	if !ok {
		return
	}
	plans, err := s.jobs.PeerReplicationPlans(r.Context(), user.OrganizationID, r.PathValue("id"), r.PathValue("vm"))
	if err != nil {
		s.writePeerReplicationPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plans)
}

func (s *Server) savePeerReplicationPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicatePeerDiskPermission)
	if !ok {
		return
	}
	var body jobs.PeerReplicationPlanInput
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	plan, err := s.jobs.SavePeerReplicationPlan(r.Context(), user, r.PathValue("id"), r.PathValue("vm"),
		r.PathValue("destination"), r.PathValue("store"), body)
	if err != nil {
		s.writePeerReplicationPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) writePeerReplicationPlanError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_replication_plan", "Provide a source datastore, a datastore on a different host, an interval and an RPO target in minutes.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The host or VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_replication_plan_changed", "Reload the replication plan before editing it.")
	case errors.Is(err, jobs.ErrPeerReplicationManaged):
		writeError(w, http.StatusConflict, "vm_peer_replication_managed", "Manage this replication schedule in its recovery plan.")
	case errors.Is(err, jobs.ErrPeerReplicationPermission):
		writeError(w, http.StatusForbidden, "vm_peer_replication_permission_revoked", "Peer replication privileges are required.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The selected source or destination is unavailable for replication.")
	default:
		s.internalError(w, "manage peer replication plan", err)
	}
}

func (s *Server) getPeerReplicationHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicatePeerDiskPermission)
	if !ok {
		return
	}
	ctx := r.Context()
	host, vm := r.PathValue("id"), r.PathValue("vm")
	target, store := r.URL.Query().Get("destinationHostId"), r.URL.Query().Get("destinationStoreId")
	history, err := s.jobs.PeerReplicationHistory(ctx, user.OrganizationID, host, vm)
	var point *jobs.PeerReplicationPoint
	if err == nil && (target != "" || store != "") {
		point, err = s.jobs.LatestPeerReplicationPoint(ctx, user.OrganizationID, host, vm, target, store)
	}
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_replica_transfer", "Provide a host and VM identifier, and both destination identifiers when filtering by target.")
	case err != nil:
		s.internalError(w, "read peer replication history", err)
	default:
		writeJSON(w, http.StatusOK, struct {
			Jobs          []jobs.Job                 `json:"jobs"`
			LastConfirmed *jobs.PeerReplicationPoint `json:"lastConfirmed,omitempty"`
		}{Jobs: history, LastConfirmed: point})
	}
}

func (s *Server) submitPeerReplication(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicatePeerDiskPermission)
	if !ok {
		return
	}
	var body struct {
		ID                 string `json:"id"`
		Revision           string `json:"revision"`
		SourceStoreID      string `json:"sourceStoreId"`
		DestinationHostID  string `json:"destinationHostId"`
		DestinationStoreID string `json:"destinationStoreId"`
		Live               bool   `json:"live,omitempty"`
		NewReplica         bool   `json:"newReplica,omitempty"`
	}
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	job, err := s.jobs.SubmitPeerReplication(r.Context(), user, r.PathValue("id"), body.ID, jobs.PeerReplicationRequest{
		VMID: r.PathValue("vm"), Revision: body.Revision, SourceStoreID: body.SourceStoreID,
		DestinationHostID: body.DestinationHostID, DestinationStoreID: body.DestinationStoreID, Live: body.Live, NewReplica: body.NewReplica,
	})
	var failure agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_replica_transfer", "Provide a VM revision, a source datastore and a datastore on a different host.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found on the source host.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "replica_transfer_source_unavailable", "The source host cannot start peer replication.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM or replication destination already has an active operation.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, compute.LocalReplicationConflict, "The replication identifier is already in use.")
	case errors.As(err, &failure):
		writeError(w, http.StatusConflict, failure.Code, "The VM, source or destination is not ready for replication.")
	case err != nil:
		s.internalError(w, "queue peer replication", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) resumePeerReplication(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ReplicatePeerDiskPermission)
	if !ok {
		return
	}
	err := s.jobs.ResumePeerReplication(r.Context(), user, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The replication job was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_replication_resume_unavailable", "This replication is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM or replication destination already has an active operation.")
	case err != nil:
		s.internalError(w, "resume peer replication", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
