package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/nodepreflight"
	"virtualization-platform/backend/updatecenter"
	"virtualization-platform/update-engine"
)

type nodeBootstrapStage struct {
	ManifestID  string    `json:"manifestId"`
	Version     string    `json:"version"`
	Channel     string    `json:"channel"`
	ConfirmedAt time.Time `json:"confirmedAt"`
	Reused      bool      `json:"reused"`
}

func (s *Server) stageNodeBootstrap(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, nodePreflightPermission)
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
		Channel    string `json:"channel"`
		Confirmed  bool   `json:"confirmed"`
		nodeSSHCredentials
	}
	if !decodeBody(w, r, &body, 64*1024) {
		return
	}
	if !body.Confirmed || !update.ValidID(body.ManifestID) || !update.ValidChannel(body.Channel) {
		writeError(w, http.StatusBadRequest, "node_bootstrap_approval", "Select a signed manifest and confirm the staging request.")
		return
	}
	request := body.request()
	defer request.Clear()
	var preflight nodepreflight.Report
	if err := s.db.QueryRow(r.Context(), "SELECT report FROM node_preflights WHERE organization_id=$1 AND id=$2",
		user.OrganizationID, id).Scan(&preflight); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "node_preflight_missing", "The node preflight was not found.")
			return
		}
		s.internalError(w, "read approved node preflight", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), nodepreflight.BootstrapTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil {
		s.internalError(w, "set bootstrap write deadline", err)
		return
	}
	transfer, verifier, keys, err := s.updates.OpenBootstrap(ctx, body.Channel, body.ManifestID)
	if err != nil {
		s.bootstrapStageError(w, err)
		return
	}
	defer transfer.Close()
	receipt, err := s.nodeInspector.StageBootstrap(ctx, request, preflight, body.Confirmed, transfer, verifier, keys)
	if err != nil {
		s.bootstrapStageError(w, err)
		return
	}
	result := nodeBootstrapStage{ManifestID: receipt.ID, Version: receipt.Manifest.Version, Channel: receipt.Manifest.Channel, Reused: receipt.Reused}
	if err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO node_bootstrap_stages (preflight_id,manifest_id,actor_id,version,channel,reused)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (preflight_id,manifest_id) DO UPDATE
			SET actor_id=EXCLUDED.actor_id,reused=EXCLUDED.reused,confirmed_at=now() RETURNING confirmed_at`,
			id, result.ManifestID, user.ID, result.Version, result.Channel, result.Reused).Scan(&result.ConfirmedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,action,subject_id,result)
			VALUES ($1,$2,'node.bootstrap.stage',$3,$4)`, user.OrganizationID, user.ID, id, result.ManifestID)
		return err
	}); err != nil {
		s.internalError(w, "record node bootstrap stage", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) readBootstrapStages(ctx context.Context, organization, preflight string) ([]nodeBootstrapStage, error) {
	rows, err := s.db.Query(ctx, `SELECT s.manifest_id,s.version,s.channel,s.confirmed_at,s.reused FROM node_bootstrap_stages s
		JOIN node_preflights p ON p.id=s.preflight_id WHERE p.organization_id=$1 AND p.id=$2
		ORDER BY s.confirmed_at DESC,s.manifest_id LIMIT 10`, organization, preflight)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeBootstrapStage, error) {
		var stage nodeBootstrapStage
		err := row.Scan(&stage.ManifestID, &stage.Version, &stage.Channel, &stage.ConfirmedAt, &stage.Reused)
		return stage, err
	})
}

func (s *Server) bootstrapStageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, update.ErrDeliveryMissing):
		writeError(w, http.StatusNotFound, "update_cache_missing", "Import the approved release into the local update cache first.")
	case errors.Is(err, update.ErrDeliverySource):
		writeError(w, http.StatusConflict, "update_cache_invalid", "The cached release could not be verified.")
	case errors.Is(err, updatecenter.ErrUnavailable), errors.Is(err, nodepreflight.ErrBootstrapSource):
		writeError(w, http.StatusServiceUnavailable, "node_bootstrap_unavailable", "Configure the trusted release keys and verifier on management.")
	case errors.Is(err, nodepreflight.ErrBootstrapChanged):
		writeError(w, http.StatusConflict, "node_bootstrap_changed", "The node inventory changed. Run a fresh preflight before staging.")
	case errors.Is(err, nodepreflight.ErrBootstrapReview):
		writeError(w, http.StatusConflict, "node_bootstrap_review", "Use a compatible preflight and explicitly approve staging.")
	case errors.Is(err, nodepreflight.ErrBootstrapSpace):
		writeError(w, http.StatusConflict, "node_bootstrap_space", "There is insufficient free space under /var on the node.")
	case errors.Is(err, nodepreflight.ErrBootstrapRejected):
		writeError(w, http.StatusBadGateway, "node_bootstrap_rejected", "The node did not verify the package. Retry to recheck the local cache.")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		writeError(w, http.StatusGatewayTimeout, "node_bootstrap_interrupted", "Transfer was interrupted. Retry to recheck the local cache.")
	default:
		s.nodePreflightError(w, err)
	}
}
