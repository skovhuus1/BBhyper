package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

type CrossClusterInput struct {
	Source string `json:"source"`
	Target string `json:"target"`
	VM     string `json:"vm"`
}

func (s *Service) CrossCluster(ctx context.Context, user auth.User, id string, in *CrossClusterInput) (string, error) {
	var state string
	if !compute.ValidID(id) || s.controlRolloutMove == nil {
		return "", ErrConflict
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var admin bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM role_assignments WHERE user_id=$1 AND role_id='super-admin' AND scope_kind='organization' AND scope_id=$2)`, user.ID, user.OrganizationID).Scan(&admin); err != nil {
			return err
		}
		if !admin {
			return ErrConflict
		}
		if in == nil {
			return tx.QueryRow(ctx, "SELECT state FROM cross_cluster_moves WHERE id=$1 AND organization_id=$2", id, user.OrganizationID).Scan(&state)
		}
		if !compute.ValidID(in.VM) || !compute.ValidID(in.Source) || !compute.ValidID(in.Target) || in.Source == in.Target {
			return ErrConflict
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", id); err != nil {
			return err
		}
		var saved CrossClusterInput
		err := tx.QueryRow(ctx, `SELECT source_host::text,target_host::text,vm::text,state FROM cross_cluster_moves WHERE id=$1 AND organization_id=$2 FOR UPDATE`, id, user.OrganizationID).Scan(&saved.Source, &saved.Target, &saved.VM, &state)
		if err == nil {
			if saved != *in {
				return ErrConflict
			}
			if state != "paused" {
				return nil
			}
			_, err = tx.Exec(ctx, `UPDATE cross_cluster_moves SET state='queued',actor=$2,changed_at=now() WHERE id=$1`, id, user.ID)
		} else if errors.Is(err, pgx.ErrNoRows) {
			cmd := compute.RolloutMove{Operation: id, Automatic: true, Phase: "prepare"}
			cmd.VM.ID = in.VM
			if err = tx.QueryRow(ctx, `SELECT a.agent_id::text,b.agent_id::text,a.cluster_id::text,b.cluster_id::text
 FROM host_connections a,host_connections b WHERE a.organization_id=$1 AND b.organization_id=$1
 AND a.id=$2 AND b.id=$3 AND a.cluster_id<>b.cluster_id`, user.OrganizationID, in.Source, in.Target).Scan(&cmd.Source, &cmd.Target, &cmd.VM.ClusterID, &cmd.DestinationCluster); err != nil || !cmd.Valid() {
				return ErrConflict
			}
			_, err = tx.Exec(ctx, `INSERT INTO cross_cluster_moves(id,organization_id,actor,source_host,target_host,vm,command) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, user.OrganizationID, user.ID, in.Source, in.Target, in.VM, cmd)
		}
		if err != nil {
			return err
		}
		state = "queued"
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,'vm.cross-cluster',$4)`, user.OrganizationID, user.ID, id, state)
		return err
	})
	return state, err
}

func (s *Service) RunCrossCluster(ctx context.Context, log *slog.Logger) {
	if s.controlRolloutMove == nil {
		return
	}
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			work, cancel := context.WithTimeout(ctx, 11*time.Minute)
			err := s.advanceCrossCluster(work)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Warn("cross-cluster migration checkpoint unavailable")
			}
		}
	}
}

func (s *Service) advanceCrossCluster(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id, org, actor, source, target string
		var cmd compute.RolloutMove
		err := tx.QueryRow(ctx, `SELECT id::text,organization_id::text,actor::text,source_host::text,target_host::text,command FROM cross_cluster_moves WHERE state IN ('queued','transferring') ORDER BY changed_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, &org, &actor, &source, &target, &cmd)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		set := func(state string) error {
			if _, e := tx.Exec(ctx, `UPDATE cross_cluster_moves SET state=$2,command=$3,changed_at=clock_timestamp() WHERE id=$1`, id, state, cmd); e != nil {
				return e
			}
			_, e := tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,'vm.cross-cluster',$4)`, org, actor, id, state)
			return e
		}
		var valid bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users u JOIN role_assignments r ON r.user_id=u.id,
 host_connections a,host_connections b WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL
 AND r.role_id='super-admin' AND r.scope_kind='organization' AND r.scope_id=$2
 AND a.organization_id=$2 AND b.organization_id=$2 AND a.id=$3 AND b.id=$4 AND a.agent_id=$5 AND b.agent_id=$6
 AND a.cluster_id=$7 AND b.cluster_id=$8 AND NOT EXISTS(SELECT FROM cluster_rollouts WHERE cluster_id IN ($7,$8) AND state='running'))`, actor, org, source, target, cmd.Source, cmd.Target, cmd.VM.ClusterID, cmd.DestinationCluster).Scan(&valid); err != nil {
			return err
		}
		if !valid || !cmd.Valid() || cmd.Operation != id {
			return set("paused")
		}
		if cmd.Phase == "prepare" {
			out, e := s.controlRolloutMove(ctx, org, target, cmd)
			if e != nil || !cmd.Matches(out) {
				return set("rejected")
			}
			out.Phase = "inspect"
			reply, e := s.controlRolloutMove(ctx, org, source, out)
			if e != nil || !out.Matches(reply) || !reply.Live {
				return set("rejected")
			}
			reply.Phase = "release"
			cmd = reply
			return set("transferring")
		}
		if cmd.Phase != "release" || !cmd.Live {
			return set("paused")
		}
		receipt, e := s.controlRolloutMove(ctx, org, source, cmd)
		if e != nil || !cmd.Matches(receipt) {
			return set("paused")
		}
		verify := cmd
		verify.Phase = "verify"
		checked, e := s.controlRolloutMove(ctx, org, target, verify)
		if e != nil || !verify.Matches(checked) {
			return set("paused")
		}
		return set("completed")
	})
}
