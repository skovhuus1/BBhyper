package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const manageMetricTokens = "metrics.tokens.manage"

func (s *Server) listMetricTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageMetricTokens)
	if !ok {
		return
	}
	tokens, err := s.auth.ListMetricTokens(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read metrics tokens", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]auth.MetricToken{"tokens": tokens})
}

func (s *Server) createMetricToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageMetricTokens)
	if !ok {
		return
	}
	var input struct {
		Name string `json:"name"`
		Days int    `json:"days"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	token, secret, err := s.auth.CreateMetricToken(r.Context(), user, input.Name, input.Days)
	switch {
	case errors.Is(err, auth.ErrMetricTokenInput):
		writeError(w, http.StatusBadRequest, "invalid_metrics_token", "Use a token name and an expiry of 1 to 365 days.")
	case err != nil:
		s.internalError(w, "create metrics token", err)
	default:
		writeJSON(w, http.StatusCreated, struct {
			Token  auth.MetricToken `json:"token"`
			Secret string           `json:"secret"`
		}{token, secret})
	}
}

func (s *Server) revokeMetricToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, manageMetricTokens)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) {
		writeError(w, http.StatusNotFound, "metrics_token_not_found", "The token was not found.")
		return
	}
	if err := s.auth.RevokeMetricToken(r.Context(), user, id); err != nil {
		if errors.Is(err, auth.ErrMetricTokenMissing) {
			writeError(w, http.StatusNotFound, "metrics_token_not_found", "The token was not found.")
		} else {
			s.internalError(w, "revoke metrics token", err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
