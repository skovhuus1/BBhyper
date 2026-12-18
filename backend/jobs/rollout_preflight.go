package jobs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func moveAdmission(ctx context.Context, tx pgx.Tx, actor auth.User, cluster string) (bool, bool, error) {
	var allowed, busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM role_assignments a JOIN role_permissions p ON p.role_id=a.role_id WHERE a.user_id=$1 AND a.scope_kind='organization' AND a.scope_id=$2 AND p.permission_id='vms.power'),
 EXISTS(SELECT 1 FROM jobs j JOIN host_connections h ON j.host_id=h.id WHERE h.cluster_id=$3 AND h.organization_id=$2 AND j.status IN ('queued','running','retrying','recovery_required') AND (j.kind LIKE 'vm.%' OR j.kind LIKE 'backup.%' OR j.kind='container.change'))`, actor.ID, actor.OrganizationID, cluster).Scan(&allowed, &busy)
	return allowed, busy, err
}

// This is the same handshake for both the preview and the actual move.
// prepare issues a shared-disk challenge for the next generation. Only a
// durable rollout may persist and dispatch the resulting release command.
func (s *Service) probeRolloutMove(ctx context.Context, tx pgx.Tx, org, source, target string, cmd compute.RolloutMove) (compute.RolloutMove, bool, error) {
	var empty compute.RolloutMove
	err := tx.QueryRow(ctx, `SELECT h.agent_id::text FROM host_connections h JOIN host_resources v ON v.host_id=h.id
		WHERE h.id=$1 AND h.organization_id=$2 AND h.cluster_id=$3 AND v.kind='vm' AND v.present AND v.observation_valid
		AND v.external_id=$4 AND v.observed_state->>'status'='stopped'
		AND v.observed_at BETWEEN clock_timestamp()-interval '2 minutes' AND clock_timestamp()+interval '30 seconds'`,
		target, org, cmd.VM.ClusterID, cmd.VM.ID).Scan(&cmd.Target)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, err
	}
	out, err := s.controlRolloutMove(ctx, org, target, cmd)
	if err != nil || !cmd.Matches(out) {
		return empty, false, nil
	}
	probe := out
	probe.Phase = "inspect"
	reply, err := s.controlRolloutMove(ctx, org, source, probe)
	if err != nil || !probe.Matches(reply) {
		return empty, false, nil
	}
	out.Live = reply.Live
	return out, true, nil
}

type MoveCheck struct {
	Source string `json:"source"`
	Target string `json:"target"`
	VM     string `json:"vm"`
}

// Check one selection per request so a large maintenance plan does not
// hold a cluster lock across every guest. A check never reserves a move.
func (s *Service) CheckRolloutMove(ctx context.Context, actor auth.User, cluster string, in MoveCheck) (bool, error) {
	if !compute.ValidID(cluster) || !compute.ValidID(in.Source) || !compute.ValidID(in.Target) || !compute.ValidID(in.VM) || in.Source == in.Target {
		return false, ErrInvalid
	}
	if s.controlRolloutMove == nil {
		return false, ErrConflict
	}
	var live bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Serialize challenge generation with admission and the rollout worker.
		var locked string
		err := tx.QueryRow(ctx, `SELECT id::text FROM host_clusters WHERE id=$1 AND organization_id=$2 FOR UPDATE`, cluster, actor.OrganizationID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		allowed, busy, err := moveAdmission(ctx, tx, actor, cluster)
		if err != nil {
			return err
		}
		if !allowed || busy {
			return ErrConflict
		}
		cmd := compute.RolloutMove{Operation: compute.NewID(), Phase: "prepare", Automatic: true}
		cmd.VM.ClusterID = cluster
		cmd.VM.ID = in.VM
		err = tx.QueryRow(ctx, `SELECT h.agent_id::text FROM host_connections h JOIN host_resources v ON v.host_id=h.id
			WHERE h.id=$1 AND h.organization_id=$2 AND h.cluster_id=$3 AND v.kind='vm' AND v.present AND v.observation_valid
			AND v.external_id=$4 AND v.observed_state->>'status'='running'
			AND v.observed_at BETWEEN clock_timestamp()-interval '2 minutes' AND clock_timestamp()+interval '30 seconds'
			AND (SELECT count(*) FROM host_connections WHERE cluster_id=$3 AND organization_id=$2) BETWEEN 2 AND 128
			AND COALESCE(cluster_reboot_blocker($3,$2,$1,NULL),'') IN ('','guests')
			AND NOT EXISTS(SELECT 1 FROM cluster_rollouts WHERE cluster_id=$3 AND state IN ('running','paused'))
			AND NOT EXISTS(SELECT 1 FROM cross_cluster_moves WHERE organization_id=$2 AND vm::text=$4 AND state IN ('queued','transferring','paused'))`,
			in.Source, actor.OrganizationID, cluster, in.VM).Scan(&cmd.Source)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		out, ok, err := s.probeRolloutMove(ctx, tx, actor.OrganizationID, in.Source, in.Target, cmd)
		if err != nil {
			return err
		}
		if !ok {
			return ErrConflict
		}
		live = out.Live
		return nil
	})
	return live, err
}
