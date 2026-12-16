package jobs

import (
	"context"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func startEvacuation(ctx context.Context, tx pgx.Tx, actor auth.User, cluster string, in RolloutApproval) error {
	if !compute.ValidID(in.Source) || len(in.Hosts) > 0 || in.Action == "migrate" && (!compute.ValidID(in.Target) || in.Target == in.Source || !compute.ValidID(in.VM)) || in.Action == "maintenance" && (in.Target != "" || in.VM != "") {
		return ErrInvalid
	}
	if _, err := tx.Exec(ctx, "SELECT id FROM host_clusters WHERE id=$1 AND organization_id=$2 FOR UPDATE", cluster, actor.OrganizationID); err != nil {
		return err
	}
	var allowed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM role_assignments a JOIN role_permissions p ON p.role_id=a.role_id WHERE a.user_id=$1 AND a.scope_kind='organization' AND a.scope_id=$2 AND p.permission_id='vms.power')`, actor.ID, actor.OrganizationID).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrConflict
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM host_connections WHERE cluster_id=$1 AND organization_id=$2 ORDER BY id=$3 DESC,id`, cluster, actor.OrganizationID, in.Source)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(ids) < 2 || len(ids) > 128 || ids[0] != in.Source {
		return ErrConflict
	}
	steps := make([]RolloutStep, 0, len(ids))
	found := in.Target == ""
	for _, id := range ids {
		if id == in.Target {
			found = true
		}
		steps = append(steps, RolloutStep{Host: id, Automatic: true, Operation: compute.NewID()})
	}
	if !found {
		return ErrConflict
	}
	steps[0].Mode = in.Action
	steps[0].VM = in.VM
	steps[0].Target = in.Target
	tag, err := tx.Exec(ctx, `INSERT INTO cluster_rollouts(id,organization_id,cluster_id,actor_id,steps,evacuate) VALUES($1,$2,$3,$4,$5,true) ON CONFLICT DO NOTHING`, in.ID, actor.OrganizationID, cluster, actor.ID, steps)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

// A standalone move never queues a reboot. A drained host keeps its
// admission reservation until the operator explicitly exits maintenance.
func (s *Service) advanceEvacuation(ctx context.Context, tx pgx.Tx, r Rollout, actor auth.User, set func(string, string) error) error {
	step := r.Steps[0]
	if r.Index != 0 || !r.Evacuate || step.Mode != "maintenance" && step.Mode != "migrate" {
		return set("paused", "plan")
	}
	if _, err := tx.Exec(ctx, "SELECT id FROM host_clusters WHERE id=$1 AND organization_id=$2 FOR UPDATE", r.Cluster, actor.OrganizationID); err != nil {
		return err
	}
	ids := make([]string, 0, len(r.Steps))
	for _, node := range r.Steps {
		ids = append(ids, node.Host)
	}
	var n int
	var reason string
	if err := tx.QueryRow(ctx, `SELECT count(*),COALESCE(cluster_reboot_blocker($1,$2,$3,$4),'') FROM host_connections WHERE cluster_id=$1 AND organization_id=$2 AND id::text=ANY($5)`, r.Cluster, actor.OrganizationID, step.Host, step.Operation, ids).Scan(&n, &reason); err != nil {
		return err
	}
	if n != len(ids) {
		return set("paused", "membership")
	}
	if reason != "" && reason != "guests" {
		return set("paused", reason)
	}
	ok, err := rolloutGuestsHealthy(ctx, tx, r.ID)
	if err != nil {
		return err
	}
	if !ok {
		return set("paused", "guest_health")
	}
	if step.Mode == "migrate" {
		var done bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM cluster_rollout_moves WHERE rollout=$1 AND vm=$2 AND phase='confirmed')", r.ID, step.VM).Scan(&done); err != nil {
			return err
		}
		if done {
			return set("completed", "moved")
		}
		reason = "guests"
	}
	handled, err := s.advanceRolloutMove(ctx, tx, r, actor, reason, set)
	if err != nil || handled {
		return err
	}
	return set("paused", "maintenance")
}
