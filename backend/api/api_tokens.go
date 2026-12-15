package api

import (
	"errors"
	"net/http"
	"strings"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

// Match the registered ServeMux pattern, never a URL prefix. A new endpoint
// does not become accessible to tokens just because it shares a permission.
var tokenReads = map[string]string{
	"GET /api/v1/features":               "features.read",
	"GET /api/v1/inventory":              "inventory.read",
	"GET /api/v1/inventory/{id}/metrics": "metrics.read",
	"GET /api/v1/jobs":                   "tasks.read",
	"GET /api/v1/jobs/running-count":     "tasks.read",
	"GET /api/v1/jobs/{id}":              "tasks.read",
	"GET /api/v1/audit":                  "audit.read",
}

func (s *Server) authorizeAPIRead(w http.ResponseWriter, r *http.Request, permission string) (auth.User, bool) {
	headers := r.Header.Values("Authorization")
	scheme, secret, _ := strings.Cut(headers[0], " ")
	if len(headers) != 1 || !strings.EqualFold(scheme, "Bearer") || s.sessionToken(r) != "" {
		writeError(w, 401, "authentication_required", "Use one bearer token without a session cookie.")
		return auth.User{}, false
	}
	user, err := s.auth.APITokenUser(r.Context(), secret)
	if errors.Is(err, auth.ErrSession) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="BBHyper API"`)
		writeError(w, 401, "authentication_required", "Invalid or expired API token.")
		return auth.User{}, false
	}
	if err != nil {
		s.internalError(w, "authenticate API token", err)
		return auth.User{}, false
	}
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || permission == "" || tokenReads[r.Pattern] != permission || !user.Can(permission) {
		writeError(w, 403, "permission_denied", "The token does not allow this action.")
		return auth.User{}, false
	}
	return user, true
}

func (s *Server) apiTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, auth.ManageAPITokens)
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method != http.MethodPost {
		items, err := s.auth.ListAPITokens(ctx, user)
		if err != nil {
			s.internalError(w, "list API tokens", err)
			return
		}
		writeJSON(w, 200, map[string]any{"tokens": items, "scopes": auth.AvailableTokenScopes(user)})
		return
	}
	if id := r.PathValue("id"); id != "" {
		if !agent.ValidID(id) {
			writeError(w, 404, "api_token_not_found", "Token not found.")
			return
		}
		err := s.auth.RevokeAPIToken(ctx, user, id)
		switch {
		case errors.Is(err, auth.ErrMetricTokenMissing):
			writeError(w, 404, "api_token_not_found", "Token not found.")
		case err != nil:
			s.internalError(w, "revoke API token", err)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	var input struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
		Days  int    `json:"days"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	item, secret, err := s.auth.CreateAPIToken(ctx, user, input.Name, input.Scope, input.Days)
	switch {
	case errors.Is(err, auth.ErrMetricTokenInput):
		writeError(w, 400, "invalid_api_token", "Use a token name and an expiry of 1 to 365 days.")
	case errors.Is(err, auth.ErrTokenScope):
		writeError(w, 403, "permission_denied", "Unavailable token scope.")
	case err != nil:
		s.internalError(w, "create API token", err)
	default:
		writeJSON(w, 201, map[string]any{"token": item, "secret": secret})
	}
}
