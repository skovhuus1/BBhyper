package api

import (
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func (s *Server) getGuestUplinks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "inventory.read")
	if !ok {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) {
		s.portGroupError(w, agent.VMError{Code: "invalid_uplink"})
		return
	}
	uplinks, err := s.inventory.GuestUplinks(r.Context(), user.OrganizationID, hostID, compute.NewID())
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	if !user.Can("metrics.read") {
		for i := range uplinks {
			uplinks[i].Traffic = nil
		}
	}
	writeJSON(w, http.StatusOK, uplinks)
}

func (s *Server) previewGuestUplink(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		network.UplinkChange
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) || !agent.ValidID(input.ID) || !input.UplinkChange.Valid() {
		s.portGroupError(w, agent.VMError{Code: "invalid_uplink"})
		return
	}
	plan, err := s.inventory.PlanGuestUplink(r.Context(), user.OrganizationID, hostID, input.ID, input.UplinkChange)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	preview, err := s.jobs.IssueGuestUplinkPreview(user, hostID, input.ID, plan)
	if err != nil {
		s.internalError(w, "issue guest uplink preview", err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) submitGuestUplink(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		jobs.GuestUplinkPreview
	}
	if !decodeBody(w, r, &input, 64<<10) {
		return
	}
	job, err := s.jobs.SubmitGuestUplink(r.Context(), user, r.PathValue("id"), input.ID, input.GuestUplinkPreview)
	if err != nil {
		if err == jobs.ErrInvalid {
			err = agent.VMError{Code: "invalid_uplink"}
		}
		s.portGroupError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}
