package api

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodepreflight"
	"virtualization-platform/update-engine"
)

const nodePreflightPermission = "nodes.preflight"

type nodeInspector interface {
	Probe(context.Context, nodepreflight.Target) (nodepreflight.HostKey, error)
	Inspect(context.Context, nodepreflight.Request) (nodepreflight.Report, error)
	StageBootstrap(context.Context, nodepreflight.Request, nodepreflight.Report, bool, *update.Delivery, string, []ed25519.PublicKey) (update.StagedUpdate, error)
	Activate(context.Context, nodepreflight.Request, nodepreflight.Report, nodepreflight.Activation) (update.BootstrapAgentReceipt, error)
	InstallDependencies(context.Context, nodepreflight.Request, nodepreflight.Report, *update.DependencyDelivery, string, []ed25519.PublicKey) (update.DependencyBootstrapResponse, error)
}

type nodeSSHCredentials struct {
	User       string `json:"user,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

func (in *nodeSSHCredentials) request() nodepreflight.Request {
	request := nodepreflight.Request{User: in.User, Password: []byte(in.Password), PrivateKey: []byte(in.PrivateKey), Passphrase: []byte(in.Passphrase)}
	in.Password, in.PrivateKey, in.Passphrase = "", "", ""
	return request
}

type savedNodePreflight struct {
	ID           string                         `json:"id"`
	Stages       []nodeBootstrapStage           `json:"stages,omitempty"`
	Enrollment   *inventory.BootstrapEnrollment `json:"enrollment,omitempty"`
	Pending      *inventory.BootstrapPending    `json:"pendingEnrollment,omitempty"`
	Dependencies []nodeDependencyInstallation   `json:"dependencies,omitempty"`
	nodepreflight.Report
}

func (s *Server) probeNodeHostKey(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, nodePreflightPermission); !ok {
		return
	}
	var body nodepreflight.Target
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	key, err := s.nodeInspector.Probe(r.Context(), body)
	if err != nil {
		s.nodePreflightError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, key)
}

func (s *Server) inspectNode(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, nodePreflightPermission)
	if !ok {
		return
	}
	var body struct {
		nodepreflight.Target
		IP          string `json:"ip"`
		Fingerprint string `json:"fingerprint"`
		Confirmed   bool   `json:"confirmed"`
		nodeSSHCredentials
	}
	if !decodeBody(w, r, &body, 64*1024) {
		return
	}
	if !body.Confirmed {
		writeError(w, http.StatusBadRequest, "node_fingerprint_confirmation", "Confirm the SSH host key before sending credentials.")
		return
	}
	request := body.request()
	request.Target, request.IP, request.Fingerprint = body.Target, body.IP, body.Fingerprint
	defer request.Clear()
	report, err := s.nodeInspector.Inspect(r.Context(), request)
	if err != nil {
		s.nodePreflightError(w, err)
		return
	}
	saved := savedNodePreflight{Report: report}
	err = pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `INSERT INTO node_preflights (organization_id,actor_id,observed_at,report)
			VALUES ($1,$2,$3,$4) RETURNING id::text`, user.OrganizationID, user.ID, report.InspectedAt, report).Scan(&saved.ID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO audit_logs (organization_id,actor_id,action,subject_id,result)
			VALUES ($1,$2,'node.preflight',$3,$4)`, user.OrganizationID, user.ID, saved.ID, report.Status)
		return err
	})
	if err != nil {
		s.internalError(w, "record node preflight", err)
		return
	}
	w.Header().Set("Location", "/api/v1/nodes/preflights/"+saved.ID)
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) readNodePreflight(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, nodePreflightPermission)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) {
		writeError(w, http.StatusNotFound, "node_preflight_missing", "The node preflight was not found.")
		return
	}
	result := savedNodePreflight{ID: id}
	err := s.db.QueryRow(r.Context(), "SELECT report FROM node_preflights WHERE organization_id=$1 AND id=$2",
		user.OrganizationID, id).Scan(&result.Report)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "node_preflight_missing", "The node preflight was not found.")
	case err != nil:
		s.internalError(w, "read node preflight", err)
	default:
		result.Stages, err = s.readBootstrapStages(r.Context(), user.OrganizationID, id)
		if err != nil {
			s.internalError(w, "read node bootstrap stages", err)
			return
		}
		result.Dependencies, err = s.readNodeDependencyInstallations(r.Context(), user.OrganizationID, id)
		if err != nil {
			s.internalError(w, "read node dependency installations", err)
			return
		}
		if s.inventory != nil {
			result.Enrollment, err = s.inventory.BootstrapEnrollment(r.Context(), user.OrganizationID, id)
			if err != nil {
				s.internalError(w, "read node bootstrap enrollment", err)
				return
			}
			if result.Enrollment == nil {
				result.Pending, err = s.inventory.BootstrapPending(r.Context(), user.OrganizationID, id)
				if err != nil {
					s.internalError(w, "read pending node bootstrap enrollment", err)
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, result)
	}
}

type nodePreflightSummary struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	Hostname    string `json:"hostname"`
	Status      string `json:"status"`
	InspectedAt string `json:"inspectedAt"`
}

func (s *Server) listNodePreflights(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, nodePreflightPermission)
	if !ok {
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT id::text,report->>'address',report->>'hostname',
		report->>'status',report->>'inspectedAt' FROM node_preflights
		WHERE organization_id=$1 ORDER BY observed_at DESC,id LIMIT 10`, user.OrganizationID)
	if err != nil {
		s.internalError(w, "list node preflights", err)
		return
	}
	result, err := pgx.AppendRows(make([]nodePreflightSummary, 0), rows, func(row pgx.CollectableRow) (nodePreflightSummary, error) {
		var item nodePreflightSummary
		err := row.Scan(&item.ID, &item.Address, &item.Hostname, &item.Status, &item.InspectedAt)
		return item, err
	})
	if err != nil {
		s.internalError(w, "list node preflights", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) nodePreflightError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, nodepreflight.ErrTarget):
		writeError(w, http.StatusBadRequest, "node_target", "Check the SSH host address and port.")
	case errors.Is(err, nodepreflight.ErrFingerprint):
		writeError(w, http.StatusConflict, "node_fingerprint", "The SSH host key did not match the confirmed fingerprint.")
	case errors.Is(err, nodepreflight.ErrCredentials):
		writeError(w, http.StatusBadRequest, "node_credentials", "Supply a password or a private key with its passphrase if required.")
	case errors.Is(err, nodepreflight.ErrRoot):
		writeError(w, http.StatusForbidden, "node_root", "The SSH account did not have root privileges.")
	case errors.Is(err, nodepreflight.ErrAuthenticate):
		writeError(w, http.StatusBadGateway, "node_authentication", "The SSH login could not be established using these credentials.")
	case errors.Is(err, nodepreflight.ErrConnect):
		writeError(w, http.StatusBadGateway, "node_connect", "The SSH host could not be reached.")
	case errors.Is(err, nodepreflight.ErrInspection):
		writeError(w, http.StatusBadGateway, "node_inspection", "The SSH host returned an invalid or incomplete inspection response.")
	case errors.Is(err, nodepreflight.ErrBusy):
		writeError(w, http.StatusServiceUnavailable, "node_busy", "The node preflight service is busy.")
	default:
		s.internalError(w, "inspect node", err)
	}
}
