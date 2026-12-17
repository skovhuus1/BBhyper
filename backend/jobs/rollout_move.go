package jobs

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

// The release intent is durable before dispatch. If the reply is lost we
// replay the same handoff, even when inventory already shows a stopped VM.
func (s *Service) advanceRolloutMove(ctx context.Context, tx pgx.Tx, r Rollout, actor auth.User, reason string, set func(string, string) error) (bool, error) {
	source := r.Steps[r.Index].Host
	var cmd compute.RolloutMove
	var target, phase string
	err := tx.QueryRow(ctx, `SELECT target_host::text,command,phase FROM cluster_rollout_moves WHERE rollout=$1 AND phase<>'confirmed' FOR UPDATE`, r.ID).Scan(&target, &cmd, &phase)
	pending := err == nil
	if !pending && !errors.Is(err, pgx.ErrNoRows) {
		return true, err
	}
	if !pending && reason == "" {
		return false, nil
	}
	var allowed, busy bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM role_assignments a JOIN role_permissions p ON p.role_id=a.role_id WHERE a.user_id=$1 AND a.scope_kind='organization' AND a.scope_id=$2 AND p.permission_id='vms.power'),
 EXISTS(SELECT 1 FROM jobs j JOIN host_connections h ON j.host_id=h.id WHERE h.cluster_id=$3 AND h.organization_id=$2 AND j.status IN ('queued','running','retrying','recovery_required') AND (j.kind LIKE 'vm.%' OR j.kind LIKE 'backup.%' OR j.kind='container.change'))`, actor.ID, actor.OrganizationID, r.Cluster).Scan(&allowed, &busy)
	if err != nil {
		return true, err
	}
	if !allowed {
		return true, set("paused", "permission")
	}
	if busy {
		return true, set("paused", "conflict")
	}
	if s.controlRolloutMove == nil {
		return true, set("paused", "move_failed")
	}
	if !pending {
		rows, err := tx.Query(ctx, `SELECT v.external_id,h.agent_id::text FROM host_resources v JOIN host_connections h ON h.id=v.host_id
 WHERE v.host_id=$1 AND v.present AND v.kind='vm' AND v.observation_valid AND v.observed_state->>'status'='running'
 AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
 AND NOT EXISTS(SELECT 1 FROM cluster_rollout_moves m WHERE m.rollout=$2 AND m.position_index=$3 AND m.vm::text=v.external_id)
 AND ($4::text='' OR v.external_id=$4)
 ORDER BY v.external_id`, source, r.ID, r.Index, r.Steps[r.Index].VM)
		if err != nil {
			return true, err
		}
		type guest struct{ VM, Agent string }
		guests, err := pgx.CollectRows(rows, pgx.RowToStructByPos[guest])
		if err != nil {
			return true, err
		}
		if len(guests) == 0 {
			return true, set("paused", "guests")
		}
		for _, g := range guests {
			vm, agent := g.VM, g.Agent
			if !compute.ValidID(vm) {
				return true, set("paused", "guests")
			}
			cmd.Operation = compute.NewID()
			cmd.Source = agent
			cmd.Phase = "prepare"
			cmd.Automatic = r.Steps[r.Index].Automatic
			cmd.VM.ClusterID = r.Cluster
			cmd.VM.ID = vm
			// Prefer a live-compatible node over every cold option. Preserve the
			// plan order among equals, preferring already updated members.
			var chosen compute.RolloutMove
			var destination string
			var fallback string
			for _, step := range r.Steps {
				if step.Host == source || r.Steps[r.Index].Target != "" && step.Host != r.Steps[r.Index].Target {
					continue
				}
				err = tx.QueryRow(ctx, `SELECT h.agent_id::text FROM host_connections h JOIN host_resources v ON v.host_id=h.id WHERE h.id=$1 AND v.kind='vm' AND v.present AND v.observation_valid AND v.external_id=$2 AND v.observed_state->>'status'='stopped' AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'`, step.Host, vm).Scan(&cmd.Target)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return true, err
				}
				out, err := s.controlRolloutMove(ctx, actor.OrganizationID, step.Host, cmd)
				if err != nil || !cmd.Matches(out) {
					continue
				}
				probe := out
				probe.Phase = "inspect"
				reply, err := s.controlRolloutMove(ctx, actor.OrganizationID, source, probe)
				if err != nil || !probe.Matches(reply) {
					continue
				}
				if !reply.Live && cmd.Automatic {
					if fallback == "" {
						fallback = step.Host
					}
					continue
				}
				out.Live = reply.Live
				chosen, destination = out, step.Host
				break
			}
			if destination == "" && fallback != "" {
				// Probing another candidate may change the shared disk challenge.
				// Reissue and validate it for the selected cold destination.
				err = tx.QueryRow(ctx, `SELECT agent_id::text FROM host_connections WHERE id=$1 AND organization_id=$2 AND cluster_id=$3`, fallback, actor.OrganizationID, r.Cluster).Scan(&cmd.Target)
				if err != nil {
					return true, err
				}
				out, err := s.controlRolloutMove(ctx, actor.OrganizationID, fallback, cmd)
				if err != nil || !cmd.Matches(out) {
					return true, set("paused", "no_target")
				}
				probe := out
				probe.Phase = "inspect"
				reply, err := s.controlRolloutMove(ctx, actor.OrganizationID, source, probe)
				if err != nil || !probe.Matches(reply) {
					return true, set("paused", "no_target")
				}
				out.Live = reply.Live
				chosen, destination = out, fallback
			}
			if destination != "" {
				_, err = tx.Exec(ctx, `INSERT INTO cluster_rollout_moves(operation,rollout,position_index,source_host,target_host,vm,command,phase) VALUES($1,$2,$3,$4,$5,$6,$7,'release')`, cmd.Operation, r.ID, r.Index, source, destination, vm, chosen)
				if err != nil {
					return true, err
				}
				if chosen.Live {
					return true, set("running", "migrating")
				}
				return true, set("running", "releasing")
			}
		}
		return true, set("paused", "no_target")
	}
	cmd.Phase = phase
	var bound bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM host_connections a,host_connections b WHERE a.id=$1 AND a.agent_id=$2 AND b.id=$3 AND b.agent_id=$4 AND a.cluster_id=$5 AND b.cluster_id=$5 AND a.organization_id=$6 AND b.organization_id=$6)`, source, cmd.Source, target, cmd.Target, r.Cluster, actor.OrganizationID).Scan(&bound)
	if err != nil {
		return true, err
	}
	if !bound || !cmd.Valid() || cmd.VM.ClusterID != r.Cluster {
		return true, set("paused", "move_failed")
	}
	host, next, status := target, "verify", "verifying"
	if phase == "release" {
		host, next, status = source, "activate", "activating"
	}
	if phase == "verify" {
		var observed bool
		err = tx.QueryRow(ctx, `SELECT count(*)=2 FROM host_resources v JOIN cluster_rollout_moves m ON m.operation=$1
 WHERE v.kind='vm' AND v.external_id=m.vm::text AND v.present AND v.observation_valid AND v.observed_at>m.changed_at
 AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
 AND ((v.host_id=m.source_host AND v.observed_state->>'status'='stopped') OR (v.host_id=m.target_host AND v.observed_state->>'status'='running'))`, cmd.Operation).Scan(&observed)
		if err != nil {
			return true, err
		}
		if !observed {
			return true, set("running", "verifying")
		}
		next, status = "confirmed", "moved"
	}
	out, err := s.controlRolloutMove(ctx, actor.OrganizationID, host, cmd)
	if err != nil || !cmd.Matches(out) {
		return true, set("paused", "move_failed")
	}
	tag, err := tx.Exec(ctx, `UPDATE cluster_rollout_moves SET phase=$2,changed_at=clock_timestamp() WHERE operation=$1 AND rollout=$3 AND position_index=$4 AND source_host=$5`, cmd.Operation, next, r.ID, r.Index, source)
	if err != nil {
		return true, err
	}
	if tag.RowsAffected() != 1 {
		return true, ErrConflict
	}
	return true, set("running", status)
}

// Serialize new work against the maintenance window. Replays of an existing
// job still pass through enqueue's actor, host and payload comparisons.
func checkRolloutAdmission(ctx context.Context, tx pgx.Tx, org, host, id string) error {
	var cluster string
	err := tx.QueryRow(ctx, `SELECT c.id::text FROM host_connections h JOIN host_clusters c ON c.id=h.cluster_id AND c.organization_id=h.organization_id WHERE h.id=$1 AND h.organization_id=$2 FOR SHARE OF c`, host, org).Scan(&cluster)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var blocked bool
	err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM jobs WHERE id=$1) AND (EXISTS(
 SELECT FROM cross_cluster_moves WHERE organization_id=$3 AND $4 IN(source_host::text,target_host::text) AND state IN ('queued','transferring','paused'))
 OR EXISTS(
 SELECT 1 FROM cluster_rollouts r WHERE r.cluster_id=$2 AND r.organization_id=$3 AND r.evacuate AND
 (((r.state='running' OR (r.state='paused' AND r.steps->0->>'mode'='maintenance')) AND (r.steps->r.position_index)->>'hostId'=$4) OR
 EXISTS(SELECT 1 FROM cluster_rollout_moves m WHERE m.rollout=r.id AND m.phase<>'confirmed' AND $4 IN (m.source_host::text,m.target_host::text)))))`, id, cluster, org, host).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrConflict
	}
	return nil
}

// A confirmed migration is not a permanent health certificate. Keep checking
// the most recent owner for each VM, including at reboot dispatch. A second
// move supersedes its earlier destination only after a new durable intent.
func rolloutGuestsHealthy(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	var healthy bool
	err := tx.QueryRow(ctx, `WITH latest AS (
 SELECT DISTINCT ON(vm) vm,target_host,phase,command FROM cluster_rollout_moves
 WHERE rollout=$1 ORDER BY vm,position_index DESC)
 SELECT NOT EXISTS(SELECT 1 FROM latest m JOIN cluster_rollouts r ON r.id=$1
 WHERE m.phase='confirmed' AND (NOT EXISTS(
 SELECT 1 FROM host_resources v JOIN host_connections h ON h.id=v.host_id
 WHERE v.host_id=m.target_host AND v.kind='vm' AND v.external_id=m.vm::text
 AND h.cluster_id=r.cluster_id AND h.organization_id=r.organization_id AND h.agent_id::text=m.command->>'target'
 AND v.observation_valid AND v.present AND v.observed_state->>'status'='running'
 AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds')
 OR EXISTS(SELECT 1 FROM host_resources v JOIN host_connections h ON h.id=v.host_id
 WHERE h.cluster_id=r.cluster_id AND h.organization_id=r.organization_id AND v.kind='vm' AND v.external_id=m.vm::text
 AND v.host_id<>m.target_host AND v.present AND (NOT v.observation_valid OR COALESCE(v.observed_state->>'status','')<>'stopped'))))`, id).Scan(&healthy)
	return healthy, err
}
