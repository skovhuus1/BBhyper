package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/update-engine"
)

type RolloutStep struct {
	Mode      string `json:"mode,omitempty"`
	VM        string `json:"vm,omitempty"`
	Target    string `json:"target,omitempty"`
	Automatic bool   `json:"automatic,omitempty"`
	Host      string `json:"hostId"`
	Revision  string `json:"revision"`
	Plan      string `json:"planId"`
	Operation string `json:"operationId"`
	Boot      string `json:"boot"`
	Version   string `json:"version"`
}
type RolloutMoveProgress struct {
	Reason string `json:"reason,omitempty"`
	Name   string `json:"name,omitempty"`
	VM     string `json:"vm"`
	From   string `json:"from"`
	To     string `json:"to"`
	Phase  string `json:"phase"`
	Live   bool   `json:"live"`
}
type Rollout struct {
	Moves    []RolloutMoveProgress `json:"moves,omitempty"`
	Evacuate bool                  `json:"evacuate"`
	ID       string                `json:"id"`
	Cluster  string                `json:"clusterId"`
	State    string                `json:"state"`
	Reason   string                `json:"reason"`
	Index    int                   `json:"index"`
	Steps    []RolloutStep         `json:"steps"`
}

const rolloutColumns = "id::text,cluster_id::text,state,reason,position_index,steps,evacuate"

func (r *Rollout) fields() []any {
	return []any{&r.ID, &r.Cluster, &r.State, &r.Reason, &r.Index, &r.Steps, &r.Evacuate}
}
func (s *Service) Rollouts(ctx context.Context, org string) ([]Rollout, error) {
	rows, err := s.db.Query(ctx, `SELECT `+rolloutColumns+`,
 (SELECT jsonb_agg(jsonb_build_object(
   'vm',m.vm,'name',COALESCE(v.observed_state->>'name',''),
   'from',m.source_host,'to',m.target_host,'phase',m.phase,
   'live',COALESCE(m.command->>'live','false')='true',
   'reason',CASE
     WHEN m.command->>'live'='true' OR NOT (m.command ? 'automatic') THEN ''
     WHEN m.command ? 'profile' THEN 'profile'
     ELSE 'layout' END) ORDER BY m.changed_at DESC)
  FROM cluster_rollout_moves m
  LEFT JOIN host_connections h ON h.id=m.source_host AND h.organization_id=r.organization_id
  LEFT JOIN host_resources v ON v.host_id=h.id AND v.kind='vm' AND v.external_id=m.vm::text
  WHERE m.rollout=r.id)
 FROM (SELECT DISTINCT ON (cluster_id) * FROM cluster_rollouts WHERE organization_id=$1 ORDER BY cluster_id,created_at DESC) r`, org)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Rollout, error) {
		var r Rollout
		err := row.Scan(append(r.fields(), &r.Moves)...)
		return r, err
	})
}

type RolloutTarget struct {
	Host     string `json:"hostId"`
	Revision string `json:"revision"`
}
type RolloutApproval struct {
	Source    string          `json:"source,omitempty"`
	Target    string          `json:"target,omitempty"`
	VM        string          `json:"vm,omitempty"`
	Automatic bool            `json:"automatic,omitempty"`
	Evacuate  bool            `json:"evacuate"`
	ID        string          `json:"id"`
	Action    string          `json:"action"`
	Approved  bool            `json:"approved"`
	Hosts     []RolloutTarget `json:"hosts"`
}

func (s *Service) ChangeRollout(ctx context.Context, actor auth.User, cluster string, input RolloutApproval) error {
	if !compute.ValidID(cluster) || !compute.ValidID(input.ID) || !input.Approved {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if input.Action == "migrate" || input.Action == "maintenance" {
			return startEvacuation(ctx, tx, actor, cluster, input)
		}
		if input.Action == "cancel" || input.Action == "resume" {
			// Wait for an in-flight handoff before checking its durable phase
			// in the following READ COMMITTED statement.
			if _, err := tx.Exec(ctx, `SELECT id FROM cluster_rollouts WHERE id=$1 AND cluster_id=$2 AND organization_id=$3 FOR UPDATE`, input.ID, cluster, actor.OrganizationID); err != nil {
				return err
			}
			from, to := "paused", "running"
			if input.Action == "cancel" {
				to = "canceled"
			}
			tag, err := tx.Exec(ctx, `UPDATE cluster_rollouts SET state=$4,reason='',changed_at=now(),actor_id=$6
 WHERE id=$1 AND cluster_id=$2 AND organization_id=$3 AND ($4<>'canceled' OR NOT EXISTS(SELECT 1 FROM cluster_rollout_moves WHERE rollout=$1 AND phase<>'confirmed')) AND (state=$5 OR ($4='canceled' AND state='running'))`, input.ID, cluster, actor.OrganizationID, to, from, actor.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrConflict
			}
			return nil
		}
		if input.Action != "start" || len(input.Hosts) < 2 || len(input.Hosts) > 128 {
			return ErrInvalid
		}
		if _, err := tx.Exec(ctx, `SELECT id FROM host_clusters WHERE id=$1 AND organization_id=$2 FOR UPDATE`, cluster, actor.OrganizationID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM host_connections WHERE organization_id=$1 AND cluster_id=$2`, actor.OrganizationID, cluster).Scan(&n); err != nil {
			return err
		}
		if n != len(input.Hosts) {
			return ErrConflict
		}
		steps := make([]RolloutStep, 0, n)
		seen := map[string]bool{}
		for _, h := range input.Hosts {
			if !compute.ValidID(h.Host) || seen[h.Host] {
				return ErrInvalid
			}
			seen[h.Host] = true
			var o update.BootNodeObservation
			err := tx.QueryRow(ctx, `SELECT boot_update FROM host_connections WHERE id=$1 AND organization_id=$2 AND cluster_id=$3 AND boot_update IS NOT NULL AND capabilities @> '{"bootReboot":true,"bootUpdates":true}' AND status='reachable' AND boot_update_seen_at BETWEEN now()-interval '2 min' AND now()+interval '30 seconds'`, h.Host, actor.OrganizationID, cluster).Scan(&o)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			u := o.Update
			if !o.Valid() || o.Revision != h.Revision || u == nil || u.State != "scheduled" || len(steps) > 0 && steps[0].Version != u.Version {
				return ErrConflict
			}
			steps = append(steps, RolloutStep{Automatic: input.Automatic, Host: h.Host, Revision: h.Revision, Plan: u.PlanID, Version: u.Version, Boot: u.ScheduledBoot, Operation: compute.NewID()})
		}
		tag, err := tx.Exec(ctx, `INSERT INTO cluster_rollouts(id,organization_id,cluster_id,actor_id,steps,evacuate) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, input.ID, actor.OrganizationID, cluster, actor.ID, steps, input.Evacuate)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrConflict
		}
		return nil
	})
}

func (s *Service) runRollouts(ctx context.Context, log *slog.Logger) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			work, stop := context.WithTimeout(ctx, 10*time.Minute)
			if err := s.evaluatePolicy(work); err != nil && ctx.Err() == nil {
				log.Error("cluster placement", "error", err)
			}
			if err := s.reconcileWorker(work); err != nil && ctx.Err() == nil {
				log.Error("cluster standby", "error", err)
			}
			if err := s.advanceRollout(work); err != nil && ctx.Err() == nil {
				log.Error("cluster rollout", "error", err)
			}
			stop()
		}
	}
}

// Persist progress and enqueue at most one reboot in the same transaction.
// A completed queue entry means the agent accepted the reboot. Only the
// matching installed receipt from a later inventory authorizes the next node.
func (s *Service) advanceRollout(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var r Rollout
		var actor auth.User
		var expired bool
		err := tx.QueryRow(ctx, `SELECT `+rolloutColumns+`,organization_id::text,actor_id::text,changed_at<now()-interval '30 minutes'
 FROM cluster_rollouts WHERE state='running' ORDER BY checked_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(append(r.fields(), &actor.OrganizationID, &actor.ID, &expired)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		set := func(state, reason string) error {
			_, err := tx.Exec(ctx, `UPDATE cluster_rollouts SET state=CASE WHEN $2='failed' AND EXISTS(SELECT 1 FROM cluster_rollout_moves m WHERE m.rollout=$1 AND m.phase<>'confirmed') THEN 'paused' ELSE $2 END,reason=$3,position_index=$4,checked_at=clock_timestamp(),
 changed_at=CASE WHEN state<>$2 OR position_index<>$4 OR (reason<>$3 AND $3 IN ('rebooting','activating','verifying','moved','releasing','migrating')) THEN now() ELSE changed_at END WHERE id=$1`, r.ID, state, reason, r.Index)
			return err
		}
		if expired {
			return set("paused", "timeout")
		}
		var allowed bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN role_assignments a ON a.user_id=u.id AND a.scope_kind='organization' AND a.scope_id=u.organization_id JOIN role_permissions p ON p.role_id=a.role_id AND p.permission_id='updates.manage' WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL)`, actor.ID, actor.OrganizationID).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return set("paused", "permission")
		}
		if r.Index >= len(r.Steps) {
			return set("failed", "plan")
		}
		var count int
		err = tx.QueryRow(ctx, "SELECT count(*) FROM host_connections WHERE cluster_id=$1 AND organization_id=$2", r.Cluster, actor.OrganizationID).Scan(&count)
		if err != nil {
			return err
		}
		if count != len(r.Steps) {
			if r.Steps[0].Mode != "" {
				return set("paused", "membership")
			}
			return set("failed", "membership")
		}
		if r.Steps[0].Mode != "" {
			return s.advanceEvacuation(ctx, tx, r, actor, set)
		}
		current := r.Steps[r.Index]
		var found, installed bool
		for i, step := range r.Steps {
			var o update.BootNodeObservation
			var fresh bool
			var runningVersion string
			err := tx.QueryRow(ctx, `SELECT boot_update,version,status='reachable' AND boot_update_seen_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds' AND last_contact BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
 FROM host_connections WHERE id=$1 AND cluster_id=$2 AND organization_id=$3 AND boot_update IS NOT NULL AND boot_update_seen_at IS NOT NULL AND last_contact IS NOT NULL FOR SHARE`, step.Host, r.Cluster, actor.OrganizationID).Scan(&o, &runningVersion, &fresh)
			if errors.Is(err, pgx.ErrNoRows) {
				return set("paused", "observation")
			}
			if err != nil {
				return err
			}
			if !o.Valid() || o.Update == nil {
				return set("paused", "observation")
			}
			u := o.Update
			if u.PlanID != step.Plan || u.Version != step.Version || u.ScheduledBoot != step.Boot {
				return set("failed", "plan")
			}
			if u.State == "failed" || u.State == "recovery_required" || u.State == "reboot_failed" {
				return set("failed", "health")
			}
			ok := u.OperationID == step.Operation && u.State == "installed"
			if i < r.Index && (!ok || runningVersion != step.Version) || i > r.Index && o.Revision != step.Revision {
				return set("failed", "plan")
			}
			if i == r.Index {
				var status string
				var pending bool
				err = tx.QueryRow(ctx, `SELECT status,cluster_reboot_pending FROM jobs WHERE id=$1 AND host_id=$2 AND organization_id=$3 AND kind='update.boot' AND request->>'action'='reboot' AND request->>'planId'=$4`, step.Operation, step.Host, actor.OrganizationID, step.Plan).Scan(&status, &pending)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				found = err == nil
				if found && status != "completed" && status != "queued" && status != "retrying" && status != "running" {
					return set("failed", "job")
				}
				if found && o.Revision != step.Revision && !ok && !(u.State == "rebooting" && u.OperationID == step.Operation) {
					return set("failed", "plan")
				}
				if !found && o.Revision != step.Revision {
					return set("failed", "plan")
				}
				installed = runningVersion == step.Version && fresh && found && status == "completed" && !pending && ok
				if found && !fresh {
					continue
				}
			}
			if !fresh {
				return set("paused", "observation")
			}
		}
		if r.Evacuate && (!found || installed) {
			healthy, err := rolloutGuestsHealthy(ctx, tx, r.ID)
			if err != nil {
				return err
			}
			if !healthy {
				return set("paused", "guest_health")
			}
		}
		if found {
			if !installed {
				return set("running", "rebooting")
			}
			r.Index++
			if r.Index == len(r.Steps) {
				return set("completed", "")
			}
			return set("running", "")
		}
		if r.Evacuate {
			if _, err := tx.Exec(ctx, `SELECT id FROM host_clusters WHERE id=$1 AND organization_id=$2 FOR UPDATE`, r.Cluster, actor.OrganizationID); err != nil {
				return err
			}
		}
		var reason string
		if err := tx.QueryRow(ctx, "SELECT COALESCE(cluster_reboot_blocker($1,$2,$3,$4),'')", r.Cluster, actor.OrganizationID, current.Host, current.Operation).Scan(&reason); err != nil {
			return err
		}
		if r.Evacuate && (reason == "guests" || reason == "") {
			handled, err := s.advanceRolloutMove(ctx, tx, r, actor, reason, set)
			if err != nil || handled {
				return err
			}
		}
		if reason != "" {
			return set("paused", reason)
		}
		err = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error {
			_, err := enqueueBootUpdate(ctx, inner, actor, current.Host, current.Operation, BootUpdateRequest{RolloutID: r.ID, BootNodeCommand: update.BootNodeCommand{Action: "reboot", OperationID: current.Operation, PlanID: current.Plan, Revision: current.Revision}})
			return err
		})
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			return set("paused", "conflict")
		}
		if err != nil {
			return err
		}
		return set("running", "rebooting")
	})
}
