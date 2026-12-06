package api

import (
	"net/http"

	"virtualization-platform/network-engine"
)

func (s *Server) previewSharedPortGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID      string   `json:"id"`
		HostIDs []string `json:"hostIds"`
		network.PortGroup
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	preview, err := s.jobs.PreviewSharedPortGroup(r.Context(), user, input.ID, input.HostIDs,
		input.PortGroup, s.inventory.PlanPortGroup)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) submitSharedPortGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID                     string `json:"id"`
		Token                  string `json:"previewToken"`
		SharedNetworkConfirmed bool   `json:"sharedNetworkConfirmed"`
	}
	if !decodeBody(w, r, &input, 16384) {
		return
	}
	if !input.SharedNetworkConfirmed {
		writeError(w, http.StatusBadRequest, "shared_port_group_network_confirmation", "Confirm that the selected hosts use the same layer 2 network for this VLAN.")
		return
	}
	job, err := s.jobs.SubmitSharedPortGroup(r.Context(), user, input.ID, input.Token)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeSharedPortGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	if err := s.jobs.ResumeSharedPortGroup(r.Context(), user, r.PathValue("id")); err != nil {
		s.portGroupError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
