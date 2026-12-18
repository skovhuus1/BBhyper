package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
)

func (s *Server) pairingAdmin(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	user, ok := s.authorize(w, r, "nodes.install-pxe")
	if !ok {
		return user, false
	}
	if !user.Can("connections.manage") || !s.secure || len(r.Header.Values("Authorization")) != 0 {
		writeError(w, 403, "permission_denied", "Pairing requires a secure administrator session.")
		return user, false
	}
	return user, true
}

// Only the installed local agent can be disclosed. Never decrypt a remote
// connection or include credentials in inventory, audit or error responses.
func (s *Server) localToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.pairingAdmin(w, r)
	if !ok {
		return
	}
	var input struct {
		Confirmed bool `json:"confirmed"`
	}
	if !decodeBody(w, r, &input, 128) {
		return
	}
	if !input.Confirmed {
		writeError(w, 400, "confirmation_required", "Confirm local token access.")
		return
	}
	if s.localAgent == nil || !agent.ValidToken(s.localAgent.Token) {
		writeError(w, 409, "node_pair_unavailable", "Local agent unavailable.")
		return
	}
	tag, err := s.db.Exec(r.Context(), `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result)
 SELECT h.organization_id,$2,h.id,'node.local-token.view','approved' FROM host_connections h
 WHERE h.organization_id=$1 AND h.endpoint='https://127.0.0.1:9450'
 AND EXISTS(SELECT 1 FROM role_assignments a WHERE a.user_id=$2 AND a.role_id='super-admin'
 AND a.scope_kind='organization' AND a.scope_id=h.organization_id)`, user.OrganizationID, user.ID)
	if err != nil {
		s.internalError(w, "audit local credential access", err)
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 403, "permission_denied", "Local administrator required.")
		return
	}
	writeJSON(w, 200, map[string]string{"token": s.localAgent.Token, "certificate": s.localAgent.Certificate})
}

func (s *Server) localPairing(w http.ResponseWriter, r *http.Request) {
	user, ok := s.pairingAdmin(w, r)
	if !ok {
		return
	}
	if s.localAgent == nil || s.inventory == nil {
		writeError(w, 409, "node_pair_unavailable", "Local pairing requires an installed all-in-one host.")
		return
	}
	var input agent.LocalPairingInput
	if r.Method == http.MethodPost {
		if !decodeBody(w, r, &input, 2048) {
			return
		}
		if !input.Confirmed || !input.Valid() || input.Origin == s.origin {
			writeError(w, 400, "node_pair_invalid", "Check the management origin and pairing code.")
			return
		}
	}
	state, err := s.inventory.LocalPairing(r.Context(), user, s.localAgent.Token, s.localAgent.Certificate, input)
	if err != nil {
		var failure agent.VMError
		if errors.As(err, &failure) {
			switch failure.Code {
			case "node_pair_busy", "node_pair_identity", "node_pair_failed":
				writeError(w, 409, failure.Code, "Local pairing did not finish.")
				return
			}
		}
		writeError(w, 503, "node_pair_unavailable", "Local pairing is unavailable.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, state)
}

func (s *Server) pairCluster(w http.ResponseWriter, r *http.Request) {
	user, ok := s.pairingAdmin(w, r)
	if !ok {
		return
	}
	var body inventory.PairClusterInput
	if !decodeBody(w, r, &body, 2048) {
		return
	}
	id, err := s.inventory.PairCluster(r.Context(), user, body)
	switch {
	case errors.Is(err, inventory.ErrInput):
		writeError(w, 400, "node_pair_input", "Choose two different hosts and a cluster name.")
	case errors.Is(err, inventory.ErrExists):
		writeError(w, 409, "node_pair_exists", "A cluster with this name already exists.")
	case err != nil:
		s.managedJoinError(w, err)
	default:
		writeJSON(w, 201, map[string]string{"id": id})
	}
}
