package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

type RecoveryPlanRun struct {
	ID               string     `json:"id"`
	PlanID           string     `json:"planId"`
	PlanRevision     string     `json:"planRevision"`
	Status           string     `json:"status"`
	StartedAt        time.Time  `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	ActualRPOSeconds *int64     `json:"actualRpoSeconds,omitempty"`
	RPOTargetMet     *bool      `json:"rpoTargetMet,omitempty"`
	ActualRTOSeconds *int64     `json:"actualRtoSeconds,omitempty"`
	RTOTargetMet     *bool      `json:"rtoTargetMet,omitempty"`
}

type RecoveryPlanRunStep struct {
	Position        int                               `json:"position"`
	VMID            string                            `json:"vmId"`
	DestinationID   string                            `json:"destinationHostId"`
	PointID         string                            `json:"pointId"`
	CapturedAt      time.Time                         `json:"capturedAt"`
	Status          string                            `json:"status"`
	ErrorCode       string                            `json:"errorCode,omitempty"`
	JobID           string                            `json:"jobId,omitempty"`
	Result          *backup.ReplicaRestoreCheckStatus `json:"result,omitempty"`
	AddressVerified *bool                             `json:"addressVerified,omitempty"`
}

type RecoveryPlanRunDetail struct {
	RecoveryPlanRun
	Config       RecoveryPlanInput     `json:"config"`
	Steps        []RecoveryPlanRunStep `json:"steps"`
	NetworkJobID string                `json:"networkJobId,omitempty"`
}

const recoveryRunColumns = `id::text,plan_id::text,plan_revision::text,status,started_at,finished_at,
	actual_rpo_seconds,rpo_target_met,actual_rto_seconds,rto_target_met`

func (run *RecoveryPlanRun) destinations() []any {
	return []any{&run.ID, &run.PlanID, &run.PlanRevision, &run.Status, &run.StartedAt,
		&run.FinishedAt, &run.ActualRPOSeconds, &run.RPOTargetMet, &run.ActualRTOSeconds, &run.RTOTargetMet}
}

func (s *Service) StartRecoveryPlanExercise(ctx context.Context, actor auth.User, planID, revision, id string) (RecoveryPlanRun, error) {
	if !agent.ValidID(planID) || !agent.ValidID(revision) || !agent.ValidID(id) {
		return RecoveryPlanRun{}, ErrInvalid
	}
	var run RecoveryPlanRun
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireReplicaExercisePermission(ctx, tx, actor); err != nil {
			return err
		}
		var plan RecoveryPlan
		err := tx.QueryRow(ctx, `SELECT `+recoveryPlanColumns+` FROM recovery_plans WHERE id=$1 AND organization_id=$2 FOR UPDATE`,
			planID, actor.OrganizationID).Scan(&plan.ID, &plan.Revision, &plan.Config, &plan.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var previousActor string
		err = tx.QueryRow(ctx, `SELECT `+recoveryRunColumns+`,actor_id::text FROM recovery_plan_runs WHERE id=$1 AND organization_id=$2`,
			id, actor.OrganizationID).Scan(append(run.destinations(), &previousActor)...)
		if err == nil {
			if run.PlanID != planID || run.PlanRevision != revision || previousActor != actor.ID {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if revision != plan.Revision {
			return ErrConflict
		}
		if !plan.Config.valid() {
			return agent.ErrProtocol
		}
		if err := checkRecoveryPlanSites(ctx, tx, actor.OrganizationID, plan.Config); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO recovery_plan_runs(id,organization_id,plan_id,plan_revision,actor_id,configuration)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (id) DO NOTHING RETURNING `+recoveryRunColumns,
			id, actor.OrganizationID, planID, revision, actor.ID, plan.Config).Scan(run.destinations()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		var oldest time.Time
		rpoKnown := true
		networked := plan.Config.networked()
		network := preparedNetworkRecovery{PlanRunID: id}
		multipleDestinations := false
		var networkJobID string
		for position, vm := range plan.Config.VMs {
			request, err := latestRecoveryPlanPoint(ctx, tx, actor.OrganizationID, vm)
			if err != nil {
				return err
			}
			if oldest.IsZero() || request.CapturedAt.Before(oldest) {
				oldest = request.CapturedAt
			}
			rpoKnown = rpoKnown && !request.CapturedAt.After(run.StartedAt)
			stepID, state := compute.NewID(), "pending"
			if networked {
				if position == 0 {
					networkJobID = stepID
				}
				state = "queued"
				network.VMs = append(network.VMs, backup.ReplicaNetworkExerciseVM{
					ReplicaRestoreCheckRequest: request.ReplicaRestoreCheckRequest,
					ReplicaExerciseNetwork:     *vm.ExerciseNetwork,
					DependsOn:                  vm.DependsOn,
				})
				network.CapturedAt = append(network.CapturedAt, request.CapturedAt)
				network.DestinationHosts = append(network.DestinationHosts, vm.DestinationHostID)
				multipleDestinations = multipleDestinations || vm.DestinationHostID != plan.Config.VMs[0].DestinationHostID
			}
			if _, err := tx.Exec(ctx, `INSERT INTO recovery_plan_run_steps(run_id,position,host_id,job_id,request,status)
				VALUES ($1,$2,$3,$4,$5,$6)`, id, position, vm.DestinationHostID, stepID, request, state); err != nil {
				return err
			}
		}
		if networkJobID != "" {
			if !multipleDestinations {
				network.DestinationHosts = nil
			}
			if err := enqueueNetworkRecovery(ctx, tx, actor, plan.Config.VMs[0].DestinationHostID, networkJobID, network); err != nil {
				return err
			}
		} else if rpoKnown {
			run.ActualRPOSeconds = backup.RecoverySeconds(oldest, run.StartedAt)
			met := !run.StartedAt.After(oldest.Add(time.Duration(plan.Config.RPOSeconds) * time.Second))
			run.RPOTargetMet = &met
			if _, err := tx.Exec(ctx, `UPDATE recovery_plan_runs SET actual_rpo_seconds=$2,rpo_target_met=$3 WHERE id=$1`,
				id, run.ActualRPOSeconds, met); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.recovery-plan.exercise','running')`, actor.OrganizationID, actor.ID, id)
		return err
	})
	var databaseError *pgconn.PgError
	if errors.As(err, &databaseError) && databaseError.ConstraintName == "recovery_plan_active_run" {
		return RecoveryPlanRun{}, ErrRecoveryPlanRunning
	}
	return run, err
}

func latestRecoveryPlanPoint(ctx context.Context, tx pgx.Tx, org string, vm RecoveryPlanVM) (preparedReplicaExercise, error) {
	var id string
	var result PeerReplicationResult
	err := tx.QueryRow(ctx, `SELECT id::text,result FROM jobs WHERE organization_id=$1 AND host_id=$2
		AND kind='vm.storage.replicate-peer' AND status='completed' AND request->>'vmId'=$3
		AND request->>'destinationHostId'=$4 AND request->>'destinationStoreId'=$5 AND result->'receipt' IS NOT NULL
		AND ($6='' OR request->>'sourceStoreId'=$6)
		ORDER BY created_at DESC,id DESC LIMIT 1`, org, vm.SourceHostID, vm.VMID, vm.DestinationHostID,
		vm.DestinationStoreID, vm.SourceStoreID).Scan(&id, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return preparedReplicaExercise{}, ErrRecoveryPlanPoint
	}
	if err != nil {
		return preparedReplicaExercise{}, err
	}
	return replicaExerciseRequest(id, vm.VMID, vm.DestinationStoreID, result, vm.RestoreCheckSettings)
}

func (s *Service) RecoveryPlanRuns(ctx context.Context, organization, planID string) ([]RecoveryPlanRun, error) {
	if !agent.ValidID(planID) {
		return nil, ErrInvalid
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_plans WHERE id=$1 AND organization_id=$2)`,
		planID, organization).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT `+recoveryRunColumns+` FROM recovery_plan_runs WHERE organization_id=$1 AND plan_id=$2
		ORDER BY started_at DESC,id DESC LIMIT 20`, organization, planID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]RecoveryPlanRun, 0), rows, func(row pgx.CollectableRow) (RecoveryPlanRun, error) {
		var run RecoveryPlanRun
		err := row.Scan(run.destinations()...)
		return run, err
	})
}

func (s *Service) RecoveryPlanRun(ctx context.Context, organization, id string) (RecoveryPlanRunDetail, error) {
	if !agent.ValidID(id) {
		return RecoveryPlanRunDetail{}, ErrInvalid
	}
	var detail RecoveryPlanRunDetail
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT `+recoveryRunColumns+`,configuration FROM recovery_plan_runs WHERE id=$1 AND organization_id=$2`,
			id, organization).Scan(append(detail.destinations(), &detail.Config)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT step.position,step.host_id::text,step.request,
			CASE WHEN step.status='queued' THEN COALESCE(j.status,step.status) ELSE step.status END,
			COALESCE(NULLIF(j.error_code,''),step.error_code),COALESCE(j.id::text,''),j.result
			FROM recovery_plan_run_steps step LEFT JOIN jobs j ON j.id=step.job_id AND j.organization_id=$2
				AND j.kind='vm.replica.check' AND j.host_id=step.host_id
			WHERE step.run_id=$1 ORDER BY step.position`, id, organization)
		if err != nil {
			return err
		}
		detail.Steps, err = pgx.AppendRows(make([]RecoveryPlanRunStep, 0), rows, func(row pgx.CollectableRow) (RecoveryPlanRunStep, error) {
			var step RecoveryPlanRunStep
			var request preparedReplicaExercise
			err := row.Scan(&step.Position, &step.DestinationID, &request, &step.Status, &step.ErrorCode, &step.JobID, &step.Result)
			step.VMID, step.PointID, step.CapturedAt = request.VMID, request.PointID, request.CapturedAt
			return step, err
		})
		if err != nil || !detail.Config.networked() {
			return err
		}
		return describeNetworkRecovery(ctx, tx, organization, &detail)
	})
	return detail, err
}
