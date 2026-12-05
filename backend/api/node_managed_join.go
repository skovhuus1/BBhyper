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
	if s.inventory == nil {
		s.managedJoinError(w, inventory.ErrBootstrapController)
		return
	}
	placements, err := s.inventory.ManagedJoinPlacements(r.Context(), actor.OrganizationID)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, placements)
}

func (s *Server) issueBMCJoin(w http.ResponseWriter, r *http.Request) {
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
	profile, err := s.inventory.IssueManagedJoin(r.Context(), actor, r.PathValue("id"), body, s.origin, trust)
	if err != nil {
		s.managedJoinError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, profile)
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
	case errors.Is(err, inventory.ErrExists):
		writeError(w, http.StatusConflict, "node_join_exists", "This host is already registered.")
	case errors.Is(err, inventory.ErrInput):
		writeError(w, http.StatusBadRequest, "node_join_input", "Select an existing placement, host name and assigned IPv4 address.")
	case errors.Is(err, inventory.ErrBootstrapController), errors.Is(err, nodejoin.ErrProfile):
		writeError(w, http.StatusServiceUnavailable, "node_join_trust", "Management HTTPS and controller trust must be configured for node profiles.")
	case errors.Is(err, inventory.ErrIdentity):
		writeError(w, http.StatusConflict, "node_join_identity", "The agent identity or installed version differs from the approved installation.")
	case errors.As(err, &remote), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusBadGateway, "node_join_unreachable", "Management could not confirm the installed agent over mutual TLS.")
	default:
		s.internalError(w, "managed node join", err)
	}
}
