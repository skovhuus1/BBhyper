package jobs

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/storage-engine"
)

var ErrLocalReplicationPermission = errors.New("local replication privileges are required")

type LocalReplicationPlanInput struct {
	Revision        string `json:"revision,omitempty"`
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"intervalMinutes"`
	RPOMinutes      int    `json:"rpoMinutes"`
	AllowLive       bool   `json:"allowLive,omitempty"`
}

type LocalReplicationPlan struct {
	LocalReplicationPlanInput
	ID                  string     `json:"id"`
	DestinationPoolGUID string     `json:"destinationPoolGuid,omitempty"`
	DestinationStoreID  string     `json:"destinationStoreId,omitempty"`
	NextRunAt           time.Time  `json:"nextRunAt"`
	AvailableAt         time.Time  `json:"availableAt"`
	LastJobID           string     `json:"lastJobId,omitempty"`
	LastStatus          string     `json:"lastStatus,omitempty"`
	LastError           string     `json:"lastError,omitempty"`
	LastOutcome         string     `json:"lastOutcome,omitempty"`
	LastSnapshotAt      *time.Time `json:"lastSnapshotAt,omitempty"`
	ActualRPOSeconds    *int64     `json:"actualRpoSeconds,omitempty"`
	RPOTargetMet        *bool      `json:"rpoTargetMet,omitempty"`
}

const localReplicationPlanSelect = `SELECT p.id::text,COALESCE(p.destination_pool_guid,''),COALESCE(p.destination_store_id::text,''),
	p.revision::text,p.enabled,p.interval_minutes,p.rpo_minutes,p.allow_live,
	p.next_run_at,p.available_at,COALESCE(j.id::text,''),COALESCE(j.status,''),COALESCE(j.error_code,''),p.last_outcome,
	latest.snapshot_at,now() ` + localReplicationPlanFrom

const localReplicationPlanFrom = `FROM local_replication_plans p
	LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id
	LEFT JOIN host_resources r ON r.host_id=p.host_id AND r.kind='vm' AND r.external_id=p.vm_id::text
	LEFT JOIN LATERAL (
		SELECT (previous.result->>'capturedAt')::timestamptz AS snapshot_at FROM jobs previous
		WHERE previous.kind='vm.storage.replicate' AND previous.status='completed' AND previous.organization_id=p.organization_id
			AND previous.host_id=p.host_id AND previous.request->>'vmId'=p.vm_id::text
			AND (
				(p.destination_pool_guid IS NOT NULL AND previous.request->>'destinationPoolGuid'=p.destination_pool_guid
					AND previous.request->>'sourcePoolGuid'=r.observed_state->>'systemDiskZfsPoolGuid')
				OR (p.destination_store_id IS NOT NULL AND previous.request ? 'destinationStoreId'
					AND previous.request->>'destinationStoreId'=p.destination_store_id::text)
			)
		ORDER BY previous.created_at DESC,previous.id DESC LIMIT 1
	) latest ON true`

func scanLocalReplicationPlan(row pgx.CollectableRow) (LocalReplicationPlan, error) {
	var plan LocalReplicationPlan
	var now time.Time
	err := row.Scan(&plan.ID, &plan.DestinationPoolGUID, &plan.DestinationStoreID, &plan.Revision, &plan.Enabled,
		&plan.IntervalMinutes, &plan.RPOMinutes, &plan.AllowLive, &plan.NextRunAt, &plan.AvailableAt, &plan.LastJobID,
		&plan.LastStatus, &plan.LastError, &plan.LastOutcome, &plan.LastSnapshotAt, &now)
	if err != nil {
		return LocalReplicationPlan{}, err
	}
	if plan.LastSnapshotAt != nil && !plan.LastSnapshotAt.After(now) {
		age := now.Unix() - plan.LastSnapshotAt.Unix()
		if now.Nanosecond() < plan.LastSnapshotAt.Nanosecond() {
			age--
		}
		deadline := plan.LastSnapshotAt.Unix() + int64(plan.RPOMinutes)*60
		met := now.Unix() < deadline || now.Unix() == deadline && now.Nanosecond() <= plan.LastSnapshotAt.Nanosecond()
		plan.ActualRPOSeconds, plan.RPOTargetMet = &age, &met
	}
	return plan, nil
}

func (s *Service) LocalReplicationPlans(ctx context.Context, organization, host, vm string) ([]LocalReplicationPlan, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return nil, ErrInvalid
	}
	var plans []LocalReplicationPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, organization, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, localReplicationPlanSelect+
			" WHERE p.organization_id=$1 AND p.host_id=$2 AND p.vm_id=$3 ORDER BY p.destination_pool_guid,p.destination_store_id", organization, host, vm)
		if err != nil {
			return err
		}
		plans, err = pgx.AppendRows(make([]LocalReplicationPlan, 0), rows, scanLocalReplicationPlan)
		return err
	})
	return plans, err
}

func (s *Service) SaveLocalReplicationPlan(ctx context.Context, actor auth.User, host, vm, destination string, input LocalReplicationPlanInput) (LocalReplicationPlan, error) {
	request := LocalReplicationRequest{VMID: vm, DestinationPoolGUID: destination, Live: input.AllowLive}
	if agent.ValidID(destination) {
		request.DestinationPoolGUID, request.DestinationStoreID = "", destination
	}
	if !agent.ValidID(host) || !agent.ValidID(vm) || !request.validDestination() ||
		(input.Revision != "" && !agent.ValidID(input.Revision)) || input.IntervalMinutes < 1 ||
		input.IntervalMinutes > math.MaxInt32 || input.RPOMinutes < 1 || input.RPOMinutes > math.MaxInt32 {
		return LocalReplicationPlan{}, ErrInvalid
	}
	var plan LocalReplicationPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, ReplicateLocalDiskPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrLocalReplicationPermission
		}
		if input.Enabled || input.Revision == "" {
			if err := checkLocalReplicationPlanTarget(ctx, tx, actor.OrganizationID, host, request, input.Enabled); err != nil {
				return err
			}
		}
		var id string
		if input.Revision == "" {
			err = tx.QueryRow(ctx, `INSERT INTO local_replication_plans
				(organization_id,host_id,vm_id,destination_pool_guid,destination_store_id,actor_id,enabled,interval_minutes,rpo_minutes,allow_live)
				VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,'')::uuid,$6,$7,$8,$9,$10)
				ON CONFLICT DO NOTHING RETURNING id::text`, actor.OrganizationID, host, vm,
				request.DestinationPoolGUID, request.DestinationStoreID, actor.ID,
				input.Enabled, input.IntervalMinutes, input.RPOMinutes, input.AllowLive).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE local_replication_plans SET actor_id=$5,enabled=$6,
				interval_minutes=$7,rpo_minutes=$8,allow_live=$10,revision=gen_random_uuid(),last_outcome='',available_at=now(),
				next_run_at=CASE WHEN NOT enabled AND $6 THEN now()
					WHEN interval_minutes<>$7 THEN LEAST(next_run_at,now()+make_interval(mins=>$7)) ELSE next_run_at END
				WHERE organization_id=$1 AND host_id=$2 AND vm_id=$3
					AND COALESCE(destination_pool_guid,destination_store_id::text)=$4
					AND revision=$9 RETURNING id::text`,
				actor.OrganizationID, host, vm, destination, actor.ID, input.Enabled, input.IntervalMinutes, input.RPOMinutes, input.Revision, input.AllowLive).Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		outcome := "paused"
		if input.Enabled {
			outcome = "enabled"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.replication.plan',$4)`, actor.OrganizationID, actor.ID, id, outcome); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, localReplicationPlanSelect+" WHERE p.id=$1", id)
		if err != nil {
			return err
		}
		plan, err = pgx.CollectExactlyOneRow(rows, scanLocalReplicationPlan)
		return err
	})
	return plan, err
}

func checkLocalReplicationPlanTarget(ctx context.Context, tx pgx.Tx, organization, host string, request LocalReplicationRequest, enabled bool) error {
	var vm agent.Resource
	err := tx.QueryRow(ctx, `SELECT observed_state FROM host_resources
		WHERE host_id=$1 AND kind='vm' AND external_id=$2 AND present`, host, request.VMID).Scan(&vm)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if request.DestinationStoreID != "" {
		return localReplicationStoreAvailable(ctx, tx, organization, host, vm, request.DestinationStoreID)
	}
	if !storage.ValidZFSGUID(vm.SystemDiskZFSPoolGUID) || vm.SystemDiskZFSPoolGUID == request.DestinationPoolGUID {
		return ErrInvalid
	}
	if enabled {
		return localReplicationPoolAvailable(ctx, tx, host, request.DestinationPoolGUID)
	}
	return nil
}
