package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/nodepreflight"
	"virtualization-platform/update-engine"
)

type nodeDependencyInstallation struct {
	ManifestID  string                   `json:"manifestId"`
	Packages    []string                 `json:"packages"`
	InstalledAt time.Time                `json:"installedAt"`
	CacheReused bool                     `json:"cacheReused"`
	Resumed     bool                     `json:"resumed"`
	Kernel      *update.DependencyKernel `json:"kernel,omitempty"`
}

func (s *Server) getNodeDependencyProfile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "nodes.enroll"); !ok {
		return
	}
	delivery, err := s.updates.OpenDependencies("")
	if err != nil {
		s.nodeDependencyError(w, err)
		return
	}
	defer delivery.Close()
	writeJSON(w, http.StatusOK, delivery.Profile)
}

func (s *Server) installNodeDependencies(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "nodes.enroll")
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) {
		writeError(w, http.StatusNotFound, "node_preflight_missing", "The node preflight was not found.")
		return
	}
	var body struct {
		ManifestID string `json:"manifestId"`
		Confirmed  bool   `json:"confirmed"`
		nodeSSHCredentials
	}
	if !decodeBody(w, r, &body, 64*1024) {
		return
	}
	if !body.Confirmed || !update.ValidID(body.ManifestID) {
		writeError(w, http.StatusBadRequest, "node_dependencies_approval", "Confirm the approved Debian dependency profile.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), nodepreflight.DependencyBootstrapTimeout)
	defer cancel()
	request := body.request()
	defer request.Clear()
	var approved nodepreflight.Report
	err := s.db.QueryRow(ctx, `SELECT p.report FROM node_preflights p WHERE p.organization_id=$1 AND p.id=$2
		AND EXISTS (SELECT 1 FROM node_bootstrap_stages s WHERE s.preflight_id=p.id)`, user.OrganizationID, id).Scan(&approved)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "node_dependencies_stage", "Stage a signed BBHyper package for this node first.")
		return
	}
	if err != nil {
		s.internalError(w, "read approved dependency preflight", err)
		return
	}
	var result nodeDependencyInstallation
	err = s.db.QueryRow(ctx, `SELECT manifest_id,packages,installed_at,cache_reused,resumed,kernel FROM node_dependency_installations
		WHERE preflight_id=$1 AND manifest_id=$2`, id, body.ManifestID).
		Scan(&result.ManifestID, &result.Packages, &result.InstalledAt, &result.CacheReused, &result.Resumed, &result.Kernel)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		s.internalError(w, "read existing node dependency installation", err)
		return
	}
	verifier, keys, err := s.updates.BootstrapTrust()
	if err != nil {
		s.nodeDependencyError(w, err)
		return
	}
	delivery, err := s.updates.OpenDependencies(body.ManifestID)
	if err != nil {
		s.nodeDependencyError(w, err)
		return
	}
	defer delivery.Close()
	deadline, _ := ctx.Deadline()
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil {
		s.internalError(w, "set dependency installation deadline", err)
		return
	}
	outcome, err := s.nodeInspector.InstallDependencies(ctx, request, approved, delivery, verifier, keys)
	if err != nil {
		s.nodeDependencyError(w, err)
		return
	}
	result = nodeDependencyInstallation{ManifestID: outcome.Receipt.ManifestID, Packages: outcome.Receipt.Packages,
		CacheReused: outcome.Reused, Resumed: outcome.Receipt.Resumed, Kernel: outcome.Receipt.Kernel}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO node_dependency_installations (preflight_id,manifest_id,actor_id,packages,cache_reused,resumed,kernel)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, id, result.ManifestID, user.ID, result.Packages, result.CacheReused, result.Resumed, result.Kernel)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT packages,installed_at,cache_reused,resumed,kernel FROM node_dependency_installations
			WHERE preflight_id=$1 AND manifest_id=$2`, id, result.ManifestID).
			Scan(&result.Packages, &result.InstalledAt, &result.CacheReused, &result.Resumed, &result.Kernel); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,action,subject_id,result)
			VALUES ($1,$2,'node.bootstrap.dependencies',$3,$4)`, user.OrganizationID, user.ID, id, result.ManifestID)
		return err
	})
	if err != nil {
		s.internalError(w, "record node dependency installation", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) readNodeDependencyInstallations(ctx context.Context, organization, preflight string) ([]nodeDependencyInstallation, error) {
	rows, err := s.db.Query(ctx, `SELECT d.manifest_id,d.packages,d.installed_at,d.cache_reused,d.resumed,d.kernel FROM node_dependency_installations d
		JOIN node_preflights p ON p.id=d.preflight_id WHERE p.organization_id=$1 AND p.id=$2 ORDER BY d.installed_at DESC,d.manifest_id LIMIT 10`, organization, preflight)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeDependencyInstallation, error) {
		var result nodeDependencyInstallation
		err := row.Scan(&result.ManifestID, &result.Packages, &result.InstalledAt, &result.CacheReused, &result.Resumed, &result.Kernel)
		return result, err
	})
}

func (s *Server) nodeDependencyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, update.ErrDeliveryMissing):
		writeError(w, http.StatusNotFound, "node_dependencies_missing", "Add a signed Debian dependency profile to the management server.")
	case errors.Is(err, update.ErrDeliverySource):
		writeError(w, http.StatusConflict, "node_dependencies_invalid", "The Debian dependency profile changed or could not be verified.")
	case errors.Is(err, nodepreflight.ErrDependenciesRejected):
		writeError(w, http.StatusBadGateway, "node_dependencies_rejected", "The node could not verify or install the Debian dependencies. Check its package state before retrying.")
	case errors.Is(err, nodepreflight.ErrBootstrapChanged):
		writeError(w, http.StatusConflict, "node_dependencies_changed", "The node inventory changed since preflight.")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		writeError(w, http.StatusGatewayTimeout, "node_dependencies_interrupted", "Installation was interrupted. Retry the same approved profile.")
	default:
		s.bootstrapStageError(w, err)
	}
}
