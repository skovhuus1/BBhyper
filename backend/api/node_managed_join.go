package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodejoin"
)

func (s *Server) listBMCJoinPlacements(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorizeBMCLaunch(w, r)
	if !ok {
		return
	}
	s.listJoinPlacements(w, r, actor.OrganizationID)
}

func (s *Server) listPXEJoinPlacements(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "nodes.install-pxe")
	if ok {
		s.listJoinPlacements(w, r, actor.OrganizationID)
	}
}

func (s *Server) listJoinPlacements(w http.ResponseWriter, r *http.Request, organization string) {
	if s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	placements, err := s.inventory.ManagedJoinPlacements(r.Context(), organization)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, placements)
}

type pairingCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Server) listPXEJoins(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "nodes.install-pxe")
	if !ok {
		return
	}
	if s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	joins, err := s.inventory.PXEJoinStatuses(r.Context(), actor.OrganizationID)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, joins)
}

func (s *Server) issuePXEJoinCode(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "nodes.install-pxe")
	if !ok {
		return
	}
	if !s.secure || s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	var body struct {
		inventory.ManagedJoinTarget
		nodejoin.PairingTarget
		Confirmed bool `json:"confirmed"`
	}
	if !decodeBody(w, r, &body, 8192) {
		return
	}
	if !body.Confirmed {
		writeError(w, http.StatusBadRequest, "node_join_input", "Approve the specified physical system and installer version.")
		return
	}
	trust, err := joinWebTrust()
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	code, expires, err := s.inventory.IssueManagedJoinCode(r.Context(), actor, r.PathValue("id"),
		body.ManagedJoinTarget, s.origin, trust, &body.PairingTarget)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, pairingCodeResponse{code, expires})
}

func (s *Server) issuePXETPMJoin(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "nodes.install-pxe")
	if !ok {
		return
	}
	if !s.secure || s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	var body struct {
		inventory.ManagedJoinTarget
		nodejoin.PairingTarget
		TPMFingerprint string `json:"tpmFingerprint"`
		Confirmed      bool   `json:"confirmed"`
	}
	if !decodeBody(w, r, &body, 8192) {
		return
	}
	if !body.Confirmed {
		writeError(w, http.StatusBadRequest, "node_join_input", "Approve the physical system, TPM and installer version.")
		return
	}
	trust, err := joinWebTrust()
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	boot, expires, err := s.inventory.IssuePXETPMJoin(r.Context(), actor, r.PathValue("id"), body.ManagedJoinTarget,
		body.PairingTarget, strings.ToLower(strings.TrimSpace(body.TPMFingerprint)), s.origin, trust)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		BootValue string    `json:"bootValue"`
		ExpiresAt time.Time `json:"expiresAt"`
	}{boot, expires})
}

func (s *Server) readPXETPMJoin(w http.ResponseWriter, r *http.Request) {
	if !s.secure || s.inventory == nil || r.Header.Get("Authorization") != "" {
		s.managedJoinError(w, inventory.ErrJoinDenied)
		return
	}
	var request nodejoin.TPMProfileRequest
	if !decodeBody(w, r, &request, 4096) {
		return
	}
	data, err := s.inventory.ReadPXETPMJoin(r.Context(), request)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	defer clear(data)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s *Server) issueBMCJoin(w http.ResponseWriter, r *http.Request) {
	s.issueBMCJoinProfile(w, r, false)
}

func (s *Server) issueBMCJoinCode(w http.ResponseWriter, r *http.Request) {
	s.issueBMCJoinProfile(w, r, true)
}

func (s *Server) issueBMCJoinProfile(w http.ResponseWriter, r *http.Request, codeOnly bool) {
	actor, ok := s.authorizeBMCLaunch(w, r)
	if !ok {
		return
	}
	if !s.secure || s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	var body inventory.ManagedJoinTarget
	if !decodeBody(w, r, &body, 8192) {
		return
	}
	trust, err := joinWebTrust()
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	if codeOnly {
		code, expires, err := s.inventory.IssueManagedJoinCode(r.Context(), actor, r.PathValue("id"), body, s.origin, trust, nil)
		if err != nil {
			s.managedJoinError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, pairingCodeResponse{code, expires})
		return
	}
	profile, err := s.inventory.IssueManagedJoin(r.Context(), actor, r.PathValue("id"), body, s.origin, trust)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, profile)
}

func (s *Server) readBMCJoinCode(w http.ResponseWriter, r *http.Request) {
	if !s.secure || s.inventory == nil {
		s.managedJoinError(w, inventory.ErrJoinDenied)
		return
	}
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(secret) != 43 {
		s.managedJoinError(w, inventory.ErrJoinDenied)
		return
	}
	var target nodejoin.PairingTarget
	if !decodeBody(w, r, &target, 512) {
		return
	}
	data, err := s.inventory.ReadManagedJoinCode(r.Context(), secret, target)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	defer clear(data)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func joinWebTrust() (string, error) {
	f, err := os.Open(os.Getenv("BBHYPER_NODE_JOIN_WEB_CERT_FILE"))
	if err != nil {
		return "", inventory.ErrBootstrapController
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", inventory.ErrBootstrapController
	}
	data, err := io.ReadAll(io.LimitReader(f, (128<<10)+1))
	if err != nil || len(data) == 0 || len(data) > 128<<10 {
		return "", inventory.ErrBootstrapController
	}
	return string(data), nil
}

func (s *Server) claimBMCJoin(w http.ResponseWriter, r *http.Request) {
	if !s.secure || s.inventory == nil {
		s.managedJoinError(w, inventory.ErrJoinDenied)
		return
	}
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(secret) != 43 {
		s.managedJoinError(w, inventory.ErrJoinDenied)
		return
	}
	var body nodejoin.Claim
	if !decodeBody(w, r, &body, 24<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	receipt, err := s.inventory.ClaimManagedJoin(ctx, r.PathValue("id"), secret, body)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) managedJoinError(w http.ResponseWriter, err error) {
	var remote *inventory.RemoteError
	switch {
	case errors.Is(err, inventory.ErrJoinDenied):
		writeError(w, http.StatusForbidden, "node_join_denied", "The host profile is unavailable or expired.")
	case errors.Is(err, inventory.ErrJoinPlacement):
		writeError(w, http.StatusConflict, "node_join_placement", "The chosen datacenter or cluster is unavailable.")
	case errors.Is(err, inventory.ErrPXETPMApproval):
		writeError(w, http.StatusConflict, "node_join_tpm_approved", "The TPM already has a current approval for this system and version.")
	case errors.Is(err, inventory.ErrExists):
		writeError(w, http.StatusConflict, "node_join_exists", "This host is already registered.")
	case errors.Is(err, inventory.ErrInput):
		writeError(w, http.StatusBadRequest, "node_join_input", "Select an existing placement, host name and assigned IPv4 address.")
	case errors.Is(err, inventory.ErrBootstrapController), errors.Is(err, nodejoin.ErrProfile), errors.Is(err, nodejoin.ErrPairing):
		writeError(w, http.StatusServiceUnavailable, "node_join_trust", "Management HTTPS and controller trust must be configured for node profiles.")
	case errors.Is(err, inventory.ErrIdentity):
		writeError(w, http.StatusConflict, "node_join_identity", "The agent identity or installed version differs from the approved installation.")
	case errors.As(err, &remote), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusBadGateway, "node_join_unreachable", "Management could not confirm the installed agent over mutual TLS.")
	default:
		s.internalError(w, "managed node join", err)
	}
}
