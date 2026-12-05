package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodepreflight/bmcinstall"
)

func (s *Server) authorizeBMCLaunch(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	actor, ok := s.authorize(w, r, "nodes.install-bmc")
	if ok && s.bmcInstaller == nil {
		s.bmcLaunchError(w, bmcinstall.ErrMedia)
		return actor, false
	}
	return actor, ok
}

func (s *Server) listBMCLaunches(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorizeBMCLaunch(w, r)
	if !ok {
		return
	}
	launches, err := s.bmcInstaller.List(r.Context(), actor.OrganizationID)
	if err != nil {
		s.bmcLaunchError(w, err)
		return
	}
	result := struct {
		Media    *bmcinstall.Media             `json:"media,omitempty"`
		Launches []bmcinstall.Launch           `json:"launches"`
		Joins    []inventory.ManagedJoinStatus `json:"joins,omitempty"`
	}{Launches: launches}
	if s.inventory != nil && len(launches) != 0 {
		ids := make([]string, len(launches))
		for i, launch := range launches {
			ids[i] = launch.ID
		}
		result.Joins, err = s.inventory.ManagedJoinStatuses(r.Context(), actor.OrganizationID, ids)
		if err != nil {
			s.managedJoinError(w, err)
			return
		}
	}
	if media, err := s.bmcInstaller.Media(); err == nil {
		result.Media = &media
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) queueBMCLaunch(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorizeBMCLaunch(w, r)
	if !ok {
		return
	}
	var body bmcinstall.Approval
	if !decodeBody(w, r, &body, 144<<10) {
		return
	}
	var trust string
	if body.Registration != nil {
		if !s.secure || s.inventory == nil {
			s.managedJoinError(w, inventory.ErrBootstrapController)
			return
		}
		var err error
		trust, err = joinWebTrust()
		if err != nil {
			s.managedJoinError(w, err)
			return
		}
	}
	launch, err := s.bmcInstaller.Queue(r.Context(), actor, body, s.origin, trust)
	if err != nil {
		s.bmcLaunchError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, launch)
}

func (s *Server) getBMCRegistrationImage(w http.ResponseWriter, r *http.Request) {
	if !s.secure || s.bmcInstaller == nil {
		http.NotFound(w, r)
		return
	}
	user, password, _ := r.BasicAuth()
	image, issued, err := s.bmcInstaller.ReadRegistrationImage(r.Context(), r.PathValue("id"), user, password)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="BBHyper registration media"`)
		http.Error(w, "Registration media unavailable", http.StatusUnauthorized)
		return
	}
	defer clear(image)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "registration.img", issued, bytes.NewReader(image))
}

func (s *Server) checkBMCLaunch(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorizeBMCLaunch(w, r)
	if !ok {
		return
	}
	var body struct {
		bmcinstall.Credentials
		Close bool `json:"close"`
	}
	if !decodeBody(w, r, &body, 144<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	launch, err := s.bmcInstaller.Check(ctx, actor, r.PathValue("id"), body.Credentials, body.Close)
	if err != nil {
		s.bmcLaunchError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, launch)
}

func (s *Server) bmcLaunchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, bmcinstall.ErrInput):
		writeError(w, http.StatusBadRequest, "node_bmc_launch_input", "Select an optical slot and approve starting the verified physical system.")
	case errors.Is(err, bmcinstall.ErrMedia):
		writeError(w, http.StatusServiceUnavailable, "node_bmc_media", "The configured signed installer is unavailable or changed.")
	case errors.Is(err, bmcinstall.ErrRegistrationMedia):
		writeError(w, http.StatusConflict, "node_bmc_registration_media", "Choose a compatible signed installer and dedicated Redfish USB slot.")
	case errors.Is(err, inventory.ErrJoinPlacement), errors.Is(err, inventory.ErrInput), errors.Is(err, inventory.ErrBootstrapController),
		errors.Is(err, inventory.ErrJoinDenied):
		s.managedJoinError(w, err)
	case errors.Is(err, bmcinstall.ErrConflict):
		writeError(w, http.StatusConflict, "node_bmc_launch_conflict", "This physical system or request already has a launch.")
	case errors.Is(err, bmcinstall.ErrMissing):
		writeError(w, http.StatusNotFound, "node_bmc_launch_missing", "The BMC launch was not found.")
	case errors.Is(err, bmcinstall.ErrState):
		writeError(w, http.StatusConflict, "node_bmc_launch_state", "The current launch status or observed power state prevents this action.")
	case errors.Is(err, bmcinstall.ErrCheck):
		writeError(w, http.StatusBadGateway, "node_bmc_power_check", "The BMC did not confirm the requested physical system's power state.")
	default:
		s.internalError(w, "manage BMC installer launch", err)
	}
}
