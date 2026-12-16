package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

func (s *Server) registerVMPower(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/identity/access/{resource}/power", func(w http.ResponseWriter, r *http.Request) { s.submitPower(w, r, "", "") })
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/power", func(w http.ResponseWriter, r *http.Request) {
		s.submitPower(w, r, r.PathValue("id"), "")
	})
	for _, action := range []compute.PowerAction{compute.PowerStart, compute.PowerShutdown, compute.PowerReboot,
		compute.PowerForceStop, compute.PowerPause, compute.PowerResume} {
		mux.HandleFunc("POST /api/v1/vms/{vm}/"+string(action), func(w http.ResponseWriter, r *http.Request) {
			s.submitPower(w, r, "", action)
		})
	}
}

func (s *Server) submitPower(w http.ResponseWriter, r *http.Request, host string, action compute.PowerAction) {
	permission := "vms.power"
	resource := r.PathValue("resource")
	if resource != "" {
		permission = ""
	}
	user, ok := s.authorize(w, r, permission)
	if !ok {
		return
	}
	var input struct {
		ID        string              `json:"id"`
		Action    compute.PowerAction `json:"action,omitempty"`
		Confirmed bool                `json:"confirmed,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if action == "" {
		action = input.Action
	} else if input.Action != "" && action != input.Action {
		writeError(w, http.StatusBadRequest, "invalid_vm_power", "The requested VM action does not match the endpoint.")
		return
	}
	var job jobs.Job
	var err error
	if resource != "" {
		job, err = s.jobs.SubmitScopedPower(r.Context(), user, resource, input.ID, action, input.Confirmed)
		if err == nil {
			writeJSON(w, http.StatusAccepted, map[string]string{"id": job.ID, "status": job.Status})
			return
		}
	} else {
		job, err = s.jobs.SubmitPower(r.Context(), user, host, input.ID, jobs.PowerRequest{VMID: r.PathValue("vm"), Action: action}, input.Confirmed)
	}
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_power", "Check the requested action, operation ID and confirmation.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrVMAmbiguous):
		writeError(w, http.StatusConflict, "vm_power_ambiguous", "Select the specific host for this VM.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_power_unavailable", "The host cannot perform VM power operations.")
	case err != nil:
		s.internalError(w, "queue VM power operation", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}
