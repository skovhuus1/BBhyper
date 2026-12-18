package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/updatecenter"
	"virtualization-platform/update-engine"
)

const manageUpdates = "updates.manage"

func (s *Server) registerUpdates(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/updates", s.getUpdates)
	mux.HandleFunc("GET /api/v1/updates/jobs/{id}", s.getUpdateJob)
	mux.HandleFunc("POST /api/v1/updates/clusters/{id}/rollout", s.changeRollout)
	mux.HandleFunc("POST /api/v1/updates/clusters/{id}/preflight", s.checkRolloutMove)
	mux.HandleFunc("POST /api/v1/updates/check", s.checkUpdate)
	mux.HandleFunc("POST /api/v1/updates/download", s.submitUpdateDownload)
	mux.HandleFunc("POST /api/v1/updates/jobs/{id}/{action}", s.changeUpdateDownload)
	mux.HandleFunc("POST /api/v1/updates/distribute", s.submitUpdateDelivery)
	mux.HandleFunc("POST /api/v1/updates/distributions/{id}/{action}", s.changeUpdateDelivery)
	mux.HandleFunc("POST /api/v1/updates/distributions/{id}/plan", s.submitUpdatePlan(false))
	mux.HandleFunc("POST /api/v1/updates/plans/{id}/prepare", s.submitUpdatePlan(true))
	mux.HandleFunc("POST /api/v1/updates/plans/{id}/{action}", s.changeNodePlan(false))
	mux.HandleFunc("POST /api/v1/updates/preparations/{id}/{action}", s.changeNodePlan(true))
	mux.HandleFunc("POST /api/v1/updates/preparations/{id}/schedule", s.submitBootSchedule)
	mux.HandleFunc("POST /api/v1/updates/hosts/{id}/cancel-scheduled", s.submitBootCancel)
	mux.HandleFunc("POST /api/v1/updates/hosts/{id}/reboot", s.submitBootReboot)
	mux.HandleFunc("POST /api/v1/updates/boot-jobs/{id}/{action}", s.changeBootJob)
}

func (s *Server) getUpdateJob(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	job, err := s.jobs.UpdateJob(r.Context(), user.OrganizationID, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "Update job not found.")
	case err != nil:
		s.internalError(w, "read update job", err)
	default:
		writeJSON(w, http.StatusOK, job)
	}
}

func (s *Server) getUpdates(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	downloads, err := s.jobs.UpdateDownloads(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read update download history", err)
		return
	}
	distributions, err := s.jobs.UpdateDeliveries(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read update delivery history", err)
		return
	}
	plans, err := s.jobs.UpdatePlans(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read node update plans", err)
		return
	}
	installations, err := s.inventory.UpdateInstallations(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read confirmed node updates", err)
		return
	}
	bootHosts, err := s.inventory.HostBootUpdates(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read host boot update observations", err)
		return
	}
	bootJobs, err := s.jobs.BootUpdates(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read boot update jobs", err)
		return
	}
	rollouts, err := s.jobs.Rollouts(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read cluster rollouts", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		updatecenter.Status
		Rollouts      []jobs.Rollout                 `json:"rollouts"`
		Downloads     []jobs.Job                     `json:"downloads"`
		Distributions []jobs.Job                     `json:"distributions"`
		Plans         []jobs.Job                     `json:"plans"`
		Installations []inventory.UpdateInstallation `json:"installations"`
		BootHosts     []inventory.HostBootUpdate     `json:"bootHosts"`
		BootJobs      []jobs.Job                     `json:"bootJobs"`
	}{s.updates.Status(), rollouts, downloads, distributions, plans, installations, bootHosts, bootJobs})
}

func (s *Server) submitBootSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		JobID         string `json:"jobId"`
		Revision      string `json:"revision"`
		ReplaceConfig bool   `json:"replaceConfig"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitScheduleBootUpdate(r.Context(), user, r.PathValue("id"), input.JobID, input.Revision, input.ReplaceConfig)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) submitBootCancel(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		JobID    string `json:"jobId"`
		PlanID   string `json:"planId"`
		Revision string `json:"revision"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	job, err := s.jobs.SubmitCancelBootUpdate(r.Context(), user, r.PathValue("id"), input.JobID, input.PlanID, input.Revision)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) submitBootReboot(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		JobID    string `json:"jobId"`
		PlanID   string `json:"planId"`
		Revision string `json:"revision"`
		Approved bool   `json:"approved"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !input.Approved {
		s.writeUpdateJob(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitRebootForUpdate(r.Context(), user, r.PathValue("id"), input.JobID, input.PlanID, input.Revision)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) changeBootJob(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	job, err := s.jobs.ChangeBootUpdateJob(r.Context(), user, r.PathValue("id"), r.PathValue("action"))
	s.writeUpdateJob(w, job, err)
}

func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		Channel string `json:"channel"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !update.ValidChannel(input.Channel) {
		writeError(w, http.StatusBadRequest, "invalid_update_request", "Select an update channel.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	release, err := s.updates.Check(ctx, input.Channel)
	switch {
	case errors.Is(err, updatecenter.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "updates_unavailable", "Configure the update source and signing trust first.")
	case errors.Is(err, updatecenter.ErrBusy):
		writeError(w, http.StatusConflict, "update_check_busy", "An update check is already running.")
	case errors.Is(err, update.ErrGitHubRateLimited):
		writeError(w, http.StatusServiceUnavailable, "update_source_rate_limited", "GitHub has temporarily limited requests to the release API.")
	case err != nil:
		s.log.Warn("check signed update", "error", err.Error())
		writeError(w, http.StatusBadGateway, "update_check_failed", "The release source or its signature could not be verified.")
	default:
		if s.notifications != nil {
			version := ""
			if release != nil {
				version = release.Manifest.Version
			}
			if err := s.notifications.ObserveUpdate(ctx, user.OrganizationID, input.Channel, version); err != nil {
				s.log.Warn("record signed update notification", "error", err)
			}
		}
		writeJSON(w, http.StatusOK, struct {
			Release *update.GitHubUpdate `json:"release"`
		}{release})
	}
}

func (s *Server) submitUpdateDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		jobs.UpdateDownloadRequest
		JobID string `json:"jobId"`
	}
	if !decodeBody(w, r, &input, 4096) || !s.ensureUpdateSource(w) {
		return
	}
	job, err := s.jobs.SubmitUpdateDownload(r.Context(), user, input.JobID, input.UpdateDownloadRequest)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) changeUpdateDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if action == "retry" && !s.ensureUpdateSource(w) {
		return
	}
	job, err := s.jobs.ChangeUpdateDownload(r.Context(), user, r.PathValue("id"), action)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) submitUpdateDelivery(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input struct {
		jobs.UpdateDownloadRequest
		HostID string `json:"hostId"`
		JobID  string `json:"jobId"`
	}
	if !decodeBody(w, r, &input, 4096) || !s.ensureUpdateDistribution(w) {
		return
	}
	job, err := s.jobs.SubmitUpdateDelivery(r.Context(), user, input.HostID, input.JobID, input.UpdateDownloadRequest)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) changeUpdateDelivery(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if action == "retry" && !s.ensureUpdateDistribution(w) {
		return
	}
	job, err := s.jobs.ChangeUpdateDelivery(r.Context(), user, r.PathValue("id"), action)
	s.writeUpdateJob(w, job, err)
}

func (s *Server) submitUpdatePlan(prepare bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authorize(w, r, manageUpdates)
		if !ok {
			return
		}
		var input struct {
			JobID string `json:"jobId"`
		}
		if !decodeBody(w, r, &input, 4096) || !s.ensureUpdateDistribution(w) {
			return
		}
		job, err := s.jobs.SubmitUpdatePlan(r.Context(), user, r.PathValue("id"), input.JobID, prepare)
		s.writeUpdateJob(w, job, err)
	}
}

func (s *Server) changeNodePlan(prepare bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authorize(w, r, manageUpdates)
		if !ok {
			return
		}
		action := r.PathValue("action")
		if action == "retry" && !s.ensureUpdateDistribution(w) {
			return
		}
		job, err := s.jobs.ChangeUpdatePlan(r.Context(), user, r.PathValue("id"), action, prepare)
		s.writeUpdateJob(w, job, err)
	}
}

func (s *Server) ensureUpdateDistribution(w http.ResponseWriter) bool {
	if !s.updates.Status().DistributionReady {
		writeError(w, http.StatusServiceUnavailable, "update_trust_unavailable", "Configure the trusted release signing keys first.")
		return false
	}
	return true
}

func (s *Server) ensureUpdateSource(w http.ResponseWriter) bool {
	if !s.updates.Status().Ready {
		writeError(w, http.StatusServiceUnavailable, "updates_unavailable", "Configure the update source and signing trust first.")
		return false
	}
	return true
}

func (s *Server) writeUpdateJob(w http.ResponseWriter, job jobs.Job, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_update_request", "Check the selected update and action.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "update_job_not_found", "The update job or destination host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "update_job_conflict", "The job changed before the request was applied.")
	case err != nil:
		s.internalError(w, "update job", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) checkRolloutMove(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	if !actor.Can("vms.power") || !actor.Can("inventory.read") || !actor.Can("tasks.read") {
		writeError(w, http.StatusForbidden, "permission_denied", "VM power, inventory and task access required.")
		return
	}
	var in jobs.MoveCheck
	if !decodeBody(w, r, &in, 4096) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	live, err := s.jobs.CheckRolloutMove(ctx, actor, r.PathValue("id"), in)
	if err != nil {
		s.writeUpdateJob(w, jobs.Job{}, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		jobs.MoveCheck
		Live bool `json:"live"`
	}{in, live})
}

func (s *Server) changeRollout(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, manageUpdates)
	if !ok {
		return
	}
	var input jobs.RolloutApproval
	if !decodeBody(w, r, &input, 32768) {
		return
	}
	if err := s.jobs.ChangeRollout(r.Context(), actor, r.PathValue("id"), input); err != nil {
		s.writeUpdateJob(w, jobs.Job{}, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": input.ID})
}
