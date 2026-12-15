package api

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Server) previewPortGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		agent.PortGroupChange
	}
	if !decodeBody(w, r, &input, 2048) {
		return
	}
	hostID := r.PathValue("id")
	if !agent.ValidID(hostID) || !agent.ValidID(input.ID) || !input.PortGroupChange.Valid() || input.Shared {
		s.portGroupError(w, jobs.ErrInvalid)
		return
	}
	plan, err := s.inventory.PlanPortGroup(r.Context(), user.OrganizationID, hostID, input.ID, input.PortGroupChange)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	preview, err := s.jobs.IssuePortGroupPreview(user, hostID, input.ID, plan)
	if err != nil {
		s.internalError(w, "issue port group preview", err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) submitPortGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "network.portgroups.manage")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		jobs.PortGroupPreview
	}
	if !decodeBody(w, r, &input, 2048) {
		return
	}
	job, err := s.jobs.SubmitPortGroup(r.Context(), user, r.PathValue("id"), input.ID, input.PortGroupPreview)
	if err != nil {
		s.portGroupError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) portGroupError(w http.ResponseWriter, err error) {
	var failure agent.VMError
	_ = errors.As(err, &failure)
	switch {
	case errors.Is(err, jobs.ErrNotFound), failure.Code == "host_not_found":
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "network_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPortGroupPreview):
		writeError(w, http.StatusConflict, "port_group_preview_required", "Preview this exact change on the selected host before applying it.")
	case errors.Is(err, jobs.ErrGuestUplinkPreview):
		writeError(w, http.StatusConflict, "uplink_preview_required", "Preview the change on the selected host before applying it.")
	case failure.Code == "invalid_uplink":
		writeError(w, http.StatusBadRequest, failure.Code, "Check the interface and VLANs.")
	case failure.Code == "uplink_protected", failure.Code == "uplink_changed", failure.Code == "uplink_vlan_in_use", failure.Code == "uplink_default_in_use",
		failure.Code == "uplink_unsupported", failure.Code == "vm_network_unavailable":
		writeError(w, http.StatusConflict, failure.Code, "The selected guest network operation is unavailable.")
	case errors.Is(err, jobs.ErrSharedPortGroupPreview):
		writeError(w, http.StatusConflict, "shared_port_group_preview_required", "Preview this change on the selected hosts before applying it.")
	case errors.Is(err, jobs.ErrSharedPortGroupScope):
		writeError(w, http.StatusConflict, "shared_port_group_scope", "Select reachable hosts in the same cluster that support shared port groups.")
	case errors.Is(err, jobs.ErrSharedPortGroupBusy):
		writeError(w, http.StatusConflict, "shared_port_group_busy", "Another port group operation uses this VLAN on one of the selected hosts.")
	case errors.Is(err, jobs.ErrSharedPortGroupResume):
		writeError(w, http.StatusConflict, "shared_port_group_resume_unavailable", "This shared port group job is not awaiting recovery.")
	case errors.Is(err, jobs.ErrVXLANPreview):
		writeError(w, http.StatusConflict, "vxlan_preview_required", "Preview both endpoints before applying the VXLAN change.")
	case errors.Is(err, jobs.ErrVXLANBusy):
		writeError(w, http.StatusConflict, "vxlan_endpoints_busy", "Another VXLAN job has reserved an endpoint.")
	case errors.Is(err, jobs.ErrVXLANResume):
		writeError(w, http.StatusConflict, "vxlan_resume_unavailable", "This VXLAN job is not awaiting recovery.")
	case failure.Code == "invalid_vxlan":
		writeError(w, http.StatusBadRequest, "invalid_vxlan", "Check the selected hosts, VLANs, VNI and underlay addresses.")
	case errors.Is(err, jobs.ErrInvalid), failure.Code == "invalid_port_group":
		writeError(w, http.StatusBadRequest, "invalid_port_group", "Check the port group name and VLAN.")
	case failure.Code == "port_group_exists", failure.Code == "port_group_switch_conflict",
		failure.Code == "port_group_in_use", failure.Code == "port_group_plan_changed", failure.Code == "port_group_name_unchanged",
		failure.Code == "vm_network_missing", failure.Code == "vxlan_change_rejected", failure.Code == "vxlan_endpoints_conflict",
		failure.Code == "vxlan_monitoring_required":
		writeError(w, http.StatusConflict, failure.Code, "The requested port group is unavailable.")
	case failure.Code == "host_identity":
		writeError(w, http.StatusBadGateway, "host_identity", "The agent reported an unexpected host identity.")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "host_timeout", "The host did not complete the network check.")
	default:
		writeError(w, http.StatusBadGateway, "host_unavailable", "The host did not complete the network check.")
	}
}

func addressError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, jobs.ErrIPObserved):
		writeError(w, http.StatusConflict, "ipam_observed", "An existing guest has reported the address on this VLAN.")
	case errors.Is(err, jobs.ErrIPConflict):
		writeError(w, http.StatusConflict, "ipam_conflict", "Check the address pool, reservation, host and guest name.")
	case errors.Is(err, jobs.ErrIPPermission):
		writeError(w, http.StatusForbidden, "ipam_permission", "Network management is required for a reserved address.")
	default:
		return false
	}
	return true
}

func (s *Server) addressPlan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.IPPermission)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		var c jobs.AddressChange
		if !decodeBody(w, r, &c, 4096) {
			return
		}
		err := s.jobs.ChangeAddresses(r.Context(), user, c)
		if addressError(w, err) {
			return
		}
		if errors.Is(err, jobs.ErrInvalid) {
			writeError(w, 400, "ipam_invalid", "Invalid network address parameters.")
			return
		}
		if err != nil {
			s.internalError(w, "change address plan", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	plan, err := s.jobs.AddressPlan(r.Context(), user)
	if err != nil {
		s.internalError(w, "read address plan", err)
		return
	}
	writeJSON(w, 200, plan)
}
