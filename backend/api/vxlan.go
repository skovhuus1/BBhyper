package api

import (
	"errors"
	"net/http"
	"net/netip"

	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/network-engine"
)

type vxlanEndpointInput struct {
	HostID string     `json:"hostId"`
	VLAN   uint16     `json:"vlan"`
	Local  netip.Addr `json:"local,omitempty"`
}

func (s *Server) previewVXLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID     string             `json:"id"`
		First  vxlanEndpointInput `json:"first"`
		Second vxlanEndpointInput `json:"second"`
		VNI    uint32             `json:"vni,omitempty"`
		Remove bool               `json:"remove,omitempty"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	a, b := agent.VXLANChange{VLAN: input.First.VLAN}, agent.VXLANChange{VLAN: input.Second.VLAN}
	if !input.Remove {
		a.Desired = &network.VXLAN{VNI: input.VNI, Local: input.First.Local, Peer: input.Second.Local}
		b.Desired = &network.VXLAN{VNI: input.VNI, Local: input.Second.Local, Peer: input.First.Local}
	}
	if !agent.ValidID(input.ID) || !agent.ValidID(input.First.HostID) || !agent.ValidID(input.Second.HostID) ||
		input.First.HostID == input.Second.HostID || !a.Valid() || !b.Valid() ||
		(input.Remove && (input.VNI != 0 || input.First.Local.IsValid() || input.Second.Local.IsValid())) {
		s.portGroupError(w, agent.VMError{Code: "invalid_vxlan"})
		return
	}
	first := jobs.VXLANEndpoint{HostID: input.First.HostID}
	second := jobs.VXLANEndpoint{HostID: input.Second.HostID}
	gather, ctx := errgroup.WithContext(r.Context())
	gather.Go(func() error {
		var err error
		first.VXLANPreview, err = s.inventory.PlanVXLAN(ctx, user.OrganizationID, first.HostID, input.ID, a)
		return err
	})
	gather.Go(func() error {
		var err error
		second.VXLANPreview, err = s.inventory.PlanVXLAN(ctx, user.OrganizationID, second.HostID, input.ID, b)
		return err
	})
	if err := gather.Wait(); err != nil {
		s.portGroupError(w, err)
		return
	}
	pair, err := jobs.NewVXLANPair(first, second, input.Remove)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	preview, err := s.jobs.IssueVXLANPreview(user, input.ID, pair)
	if err != nil {
		s.internalError(w, "issue VXLAN preview", err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) submitVXLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID    string `json:"id"`
		Token string `json:"previewToken"`
	}
	if !decodeBody(w, r, &input, 8192) {
		return
	}
	job, err := s.jobs.SubmitVXLAN(r.Context(), user, input.ID, input.Token)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) resumeVXLAN(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	if err := s.jobs.ResumeVXLAN(r.Context(), user, r.PathValue("id")); err != nil {
		if !errors.Is(err, jobs.ErrNotFound) && !errors.Is(err, jobs.ErrVXLANResume) {
			s.internalError(w, "resume VXLAN", err)
			return
		}
		s.portGroupError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
