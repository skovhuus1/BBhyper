package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const recoveryStepDependency = "vm_recovery_dependency_failed"
const recoveryStepJobMissing = "vm_recovery_step_unconfirmed"
const recoveryStepMapping = "vm_recovery_plan_mapping"
const recoveryStepTarget = "vm_replica_check_unavailable"
const recoveryStepBusy = "vm_replica_check_busy"

type recoveryPendingStep struct {
	position int
	host     string
	job      string
	request  preparedReplicaExercise
	status   string
	jobState string
	jobError string
	finished *time.Time
}

func (s *Service) RunRecoveryPlanExercises(ctx context.Context, log *slog.Logger) {
	runReplicationPlans(ctx, log, "process recovery plan exercises", s.advanceRecoveryPlanExercise)
}

func (s *Service) advanceRecoveryPlanExercise(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var run string
		var input RecoveryPlanInput
		var actor auth.User
		var started time.Time
		err := tx.QueryRow(ctx, `SELECT id::text,organization_id::text,actor_id::text,configuration,started_at
			FROM recovery_plan_runs WHERE status='running' AND available_at<=now()
			ORDER BY available_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&run, &actor.OrganizationID, &actor.ID, &input, &started)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		if !input.valid() {
			return agent.ErrProtocol
		}
		if input.networked() {
			processed, err = reconcileNetworkRecovery(ctx, tx, run, actor.OrganizationID, input)
			return err
		}
		rows, err := tx.Query(ctx, `SELECT step.position,step.host_id::text,step.job_id::text,step.request,
			step.status,COALESCE(j.status,''),COALESCE(j.error_code,''),j.finished_at
			FROM recovery_plan_run_steps step LEFT JOIN jobs j ON j.id=step.job_id AND j.organization_id=$2
				AND j.kind='vm.replica.check' AND j.host_id=step.host_id
			WHERE step.run_id=$1 ORDER BY step.position`, run, actor.OrganizationID)
		if err != nil {
			return err
		}
		steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (recoveryPendingStep, error) {
			var step recoveryPendingStep
			err := row.Scan(&step.position, &step.host, &step.job, &step.request, &step.status,
				&step.jobState, &step.jobError, &step.finished)
			return step, err
		})
		if err != nil {
			return err
		}
		if len(steps) != len(input.VMs) {
			return agent.ErrProtocol
		}
		completed := make(map[string]bool, len(steps))
		var lastReady time.Time
		for position, step := range steps {
			vm := input.VMs[position]
			if step.position != position || step.request.VMID != vm.VMID {
				return agent.ErrProtocol
			}
			switch step.status {
			case "completed":
				completed[vm.VMID] = true
				if step.finished != nil && step.finished.After(lastReady) {
					lastReady = *step.finished
				}
			case "failed", "skipped":
				continue
			case "queued":
				processed = step.jobState == "" || step.jobState == "completed" || step.jobState == "failed"
				return reconcileRecoveryStep(ctx, tx, run, step)
			case "pending":
				return queueRecoveryStep(ctx, tx, actor, run, step, vm, input, completed)
			}
		}
		outcome := "failed"
		var rto *int64
		var met *bool
		if len(completed) == len(steps) {
			outcome = "completed"
			rto = backup.RecoverySeconds(started, lastReady)
			if rto != nil {
				withinTarget := !lastReady.After(started.Add(time.Duration(input.RTOSeconds) * time.Second))
				met = &withinTarget
			}
		}
		_, err = tx.Exec(ctx, `UPDATE recovery_plan_runs SET status=$2,finished_at=now(),actual_rto_seconds=$3,rto_target_met=$4 WHERE id=$1`,
			run, outcome, rto, met)
		return err
	})
	return processed, err
}

func reconcileRecoveryStep(ctx context.Context, tx pgx.Tx, run string, step recoveryPendingStep) error {
	switch step.jobState {
	case "completed":
		return recordRecoveryStep(ctx, tx, run, step.position, "completed", "")
	case "failed":
		return recordRecoveryStep(ctx, tx, run, step.position, "failed", step.jobError)
	case "":
		return recordRecoveryStep(ctx, tx, run, step.position, "failed", recoveryStepJobMissing)
	default:
		return deferRecoveryRun(ctx, tx, run)
	}
}

func queueRecoveryStep(ctx context.Context, tx pgx.Tx, actor auth.User, run string, step recoveryPendingStep,
	vm RecoveryPlanVM, input RecoveryPlanInput, completed map[string]bool,
) error {
	if !step.request.Valid() || step.request.CapturedAt.IsZero() || step.host != vm.DestinationHostID ||
		step.request.StoreID != vm.DestinationStoreID {
		return agent.ErrProtocol
	}
	allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, CheckReplicaRestorePermission)
	if err != nil {
		return err
	}
	if !allowed {
		return recordRecoveryStep(ctx, tx, run, step.position, "skipped", replicaExerciseRevoked)
	}
	for _, dependency := range vm.DependsOn {
		if !completed[dependency] {
			return recordRecoveryStep(ctx, tx, run, step.position, "skipped", recoveryStepDependency)
		}
	}
	input.VMs = []RecoveryPlanVM{vm}
	err = checkRecoveryPlanSites(ctx, tx, actor.OrganizationID, input)
	if errors.Is(err, ErrRecoveryPlanMapping) {
		return recordRecoveryStep(ctx, tx, run, step.position, "failed", recoveryStepMapping)
	}
	if err != nil {
		return err
	}
	var available bool
	err = tx.QueryRow(ctx, `SELECT status='reachable' AND last_contact>=now()-interval '2 minutes'
		AND capabilities @> '{"vmReplicaRestoreCheck":true}'
		AND COALESCE(capabilities->'vmDataStores','[]'::jsonb) @> jsonb_build_array(jsonb_build_object('id',$3::text))
		FROM host_connections WHERE id=$1 AND organization_id=$2 FOR SHARE`,
		step.host, actor.OrganizationID, step.request.StoreID).Scan(&available)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !available) {
		return waitRecoveryStep(ctx, tx, run, step.position, recoveryStepTarget)
	}
	if err != nil {
		return err
	}
	if err := reserveRecoveryExerciseHosts(ctx, tx, []string{step.host}, step.job); err != nil {
		if errors.Is(err, ErrBackupCheckBusy) {
			return waitRecoveryStep(ctx, tx, run, step.position, recoveryStepBusy)
		}
		return err
	}
	err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
		_, _, err := enqueue(ctx, savepoint, actor, step.host, step.job, CheckReplicaRestore, step.request)
		return err
	})
	if replicaExerciseBusy(err) {
		return waitRecoveryStep(ctx, tx, run, step.position, recoveryStepBusy)
	}
	if err != nil {
		return err
	}
	return recordRecoveryStep(ctx, tx, run, step.position, "queued", "")
}

func waitRecoveryStep(ctx context.Context, tx pgx.Tx, run string, position int, reason string) error {
	if err := recordRecoveryStep(ctx, tx, run, position, "pending", reason); err != nil {
		return err
	}
	return deferRecoveryRun(ctx, tx, run)
}

func recordRecoveryStep(ctx context.Context, tx pgx.Tx, run string, position int, status, reason string) error {
	_, err := tx.Exec(ctx, `UPDATE recovery_plan_run_steps SET status=$3,error_code=$4 WHERE run_id=$1 AND position=$2`,
		run, position, status, reason)
	return err
}

func deferRecoveryRun(ctx context.Context, tx pgx.Tx, run string) error {
	_, err := tx.Exec(ctx, `UPDATE recovery_plan_runs SET available_at=now()+interval '5 seconds' WHERE id=$1`, run)
	return err
}
