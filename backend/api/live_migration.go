package api

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
)

func (s *Server) submitLiveMigration(w http.ResponseWriter, r *http.Request) {
	s.submitCheckedLiveMigration(w, r, s.inventory.PrepareLiveMigration)
}

type liveMigrationCheck func(context.Context, string, jobs.LiveMigrationSubmission) (jobs.LiveMigrationRequest, error)

func (s *Server) submitCheckedLiveMigration(w http.ResponseWriter, r *http.Request, check liveMigrationCheck) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	var input jobs.LiveMigrationSubmission
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	input.VMID = r.PathValue("vm")
	if !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_live_migration", "Provide a VM, different source and destination hosts, and a checked migration plan.")
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
		return
	}
	job, err := s.queueCheckedLiveMigration(r.Context(), user, input, check)
	var blocked agent.VMError
	switch {
	case errors.Is(err, inventory.ErrNotFound), errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "live_migration_destination_not_found", "The source VM or destination host was not found.")
	case errors.Is(err, jobs.ErrLiveMigrationUnavailable):
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrPowerUnavailable), errors.Is(err, cluster.ErrOwnershipConflict):
		writeError(w, http.StatusConflict, "live_migration_review_changed", "Check the destination again before submitting the migration.")
	case errors.As(err, &blocked):
		writeError(w, http.StatusConflict, blocked.Code, "The current VM or destination does not match the confirmed migration plan.")
	case err != nil:
		s.internalError(w, "queue live migration", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) queueCheckedLiveMigration(ctx context.Context, user auth.User, input jobs.LiveMigrationSubmission, check liveMigrationCheck) (jobs.Job, error) {
	job, err := s.jobs.ReplayLiveMigration(ctx, user, input)
	if !errors.Is(err, jobs.ErrNotFound) {
		return job, err
	}
	request, err := check(ctx, user.OrganizationID, input)
	if err == nil && (!request.Valid() || !request.Network.Valid() || !request.CPU.Valid() ||
		request.Preparation.Handoff.ID != input.ID || request.Preparation.Handoff.Previous.VM.ID != input.VMID || request.ReviewRevision() != input.ReviewRevision) {
		err = agent.VMError{Code: "live_migration_review_changed"}
	}
	if err != nil {
		// A concurrent retry can already have reserved or moved the VM while
		// this request was checking it. Return that job for an exact replay.
		if job, replay := s.jobs.ReplayLiveMigration(ctx, user, input); !errors.Is(replay, jobs.ErrNotFound) {
			return job, replay
		}
		return jobs.Job{}, err
	}
	return s.jobs.SubmitLiveMigration(ctx, user, input.SourceHostID, input.DestinationHostID, request)
}

func (s *Server) resumeLiveMigration(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
		return
	}
	switch err := s.jobs.ResumeLiveMigration(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The migration job was not found.")
	case errors.Is(err, jobs.ErrLiveMigrationUnavailable):
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
	case errors.Is(err, jobs.ErrLiveMigrationCannotResume):
		writeError(w, http.StatusConflict, "live_migration_resume_unavailable", "The migration does not await recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume live migration", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) cancelLiveMigration(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.migrate.live")
	if !ok {
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
		return
	}
	id := r.PathValue("id")
	switch err := s.jobs.CancelLiveMigration(r.Context(), user, id); {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The migration job was not found.")
	case errors.Is(err, jobs.ErrLiveMigrationUnavailable):
		writeError(w, http.StatusServiceUnavailable, "live_migration_unavailable", "The migration job worker is unavailable.")
	case errors.Is(err, jobs.ErrLiveMigrationCancelCutover):
		writeError(w, http.StatusConflict, "live_migration_cancel_cutover", "Cutover has already started.")
	case errors.Is(err, jobs.ErrLiveMigrationCannotCancel):
		writeError(w, http.StatusConflict, "live_migration_cancel_unavailable", "The migration job is no longer active.")
	case err != nil:
		s.internalError(w, "cancel live migration", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+id)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, struct {
			ID string `json:"id"`
		}{ID: id})
	}
}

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
