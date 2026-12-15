package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrPeerReplicationPermission = errors.New("peer replication privileges are required")
var ErrPeerReplicationManaged = errors.New("this replication schedule is managed by a recovery plan")

type PeerReplicationPlanInput struct {
	LocalReplicationPlanInput
	SourceStoreID string `json:"sourceStoreId"`
}

type PeerReplicationPlan struct {
	PeerReplicationPlanInput
	ID                 string                `json:"id"`
	DestinationHostID  string                `json:"destinationHostId"`
	DestinationStoreID string                `json:"destinationStoreId"`
	NextRunAt          time.Time             `json:"nextRunAt"`
	AvailableAt        time.Time             `json:"availableAt"`
	LastJobID          string                `json:"lastJobId,omitempty"`
	LastStatus         string                `json:"lastStatus,omitempty"`
	LastError          string                `json:"lastError,omitempty"`
	LastOutcome        string                `json:"lastOutcome,omitempty"`
	LastConfirmed      *PeerReplicationPoint `json:"lastConfirmed,omitempty"`
	RPOTargetMet       *bool                 `json:"rpoTargetMet,omitempty"`
	VMID               string                `json:"vmId"`
	RecoveryPlanID     string                `json:"recoveryPlanId,omitempty"`
	RecoveryRPOSeconds *int64                `json:"recoveryRpoSeconds,omitempty"`
}

const peerReplicationPlanSelect = `SELECT p.id::text,p.source_store_id::text,p.destination_host_id::text,p.destination_store_id::text,
	p.revision::text,p.enabled,p.interval_minutes,p.rpo_minutes,p.allow_live,p.next_run_at,p.available_at,
	COALESCE(j.id::text,''),COALESCE(j.status,''),COALESCE(j.error_code,''),p.last_outcome,p.vm_id::text,latest.id::text,latest.result,now(),
	COALESCE(p.recovery_plan_id::text,''),p.recovery_rpo_seconds ` + peerReplicationPlanFrom

const peerReplicationPlanFrom = `FROM peer_replication_plans p
	LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id
	LEFT JOIN LATERAL (
		SELECT previous.id,previous.result FROM jobs previous
		WHERE previous.kind='vm.storage.replicate-peer' AND previous.status='completed'
			AND previous.organization_id=p.organization_id AND previous.host_id=p.source_host_id
			AND previous.request->>'vmId'=p.vm_id::text AND previous.request->>'destinationHostId'=p.destination_host_id::text
			AND previous.request->>'destinationStoreId'=p.destination_store_id::text
			AND (p.recovery_plan_id IS NULL OR previous.request->>'sourceStoreId'=p.source_store_id::text)
		ORDER BY previous.created_at DESC,previous.id DESC LIMIT 1
	) latest ON true`

func scanPeerReplicationPlan(row pgx.CollectableRow) (PeerReplicationPlan, error) {
	var plan PeerReplicationPlan
	var latestID *string
	var latest *PeerReplicationResult
	var now time.Time
	err := row.Scan(&plan.ID, &plan.SourceStoreID, &plan.DestinationHostID, &plan.DestinationStoreID,
		&plan.Revision, &plan.Enabled, &plan.IntervalMinutes, &plan.RPOMinutes, &plan.AllowLive, &plan.NextRunAt,
		&plan.AvailableAt, &plan.LastJobID, &plan.LastStatus, &plan.LastError, &plan.LastOutcome, &plan.VMID, &latestID, &latest, &now,
		&plan.RecoveryPlanID, &plan.RecoveryRPOSeconds)
	if err != nil || latestID == nil {
		return plan, err
	}
	if latest == nil {
		return PeerReplicationPlan{}, agent.ErrProtocol
	}
	plan.LastConfirmed, err = confirmedPeerPoint(*latestID, plan.VMID, plan.DestinationStoreID, *latest, now.UTC())
	if err != nil {
		return PeerReplicationPlan{}, err
	}
	if plan.LastConfirmed.ActualRPOSeconds != nil {
		target := time.Duration(plan.RPOMinutes) * time.Minute
		if plan.RecoveryRPOSeconds != nil {
			target = time.Duration(*plan.RecoveryRPOSeconds) * time.Second
		}
		met := !now.After(plan.LastConfirmed.Receipt.CapturedAt.Add(target))
		plan.RPOTargetMet = &met
	}
	return plan, nil
}

func (s *Service) PeerReplicationPlans(ctx context.Context, organization, host, vm string) ([]PeerReplicationPlan, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return nil, ErrInvalid
	}
	var plans []PeerReplicationPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, organization, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, peerReplicationPlanSelect+
			" WHERE p.organization_id=$1 AND p.source_host_id=$2 AND p.vm_id=$3 ORDER BY p.destination_host_id,p.destination_store_id",
			organization, host, vm)
		if err != nil {
			return err
		}
		plans, err = pgx.AppendRows(make([]PeerReplicationPlan, 0), rows, scanPeerReplicationPlan)
		return err
	})
	return plans, err
}

func (s *Service) SavePeerReplicationPlan(ctx context.Context, actor auth.User, host, vm, destination, store string, input PeerReplicationPlanInput) (PeerReplicationPlan, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) || !agent.ValidID(input.SourceStoreID) ||
		!agent.ValidID(destination) || host == destination || !agent.ValidID(store) ||
		(input.Revision != "" && !agent.ValidID(input.Revision)) || input.IntervalMinutes < 1 ||
		input.IntervalMinutes > 525600 || input.RPOMinutes < 1 || input.RPOMinutes > 525600 {
		return PeerReplicationPlan{}, ErrInvalid
	}
	var plan PeerReplicationPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, ReplicatePeerDiskPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrPeerReplicationPermission
		}
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var managed bool
		err = tx.QueryRow(ctx, `SELECT recovery_plan_id IS NOT NULL FROM peer_replication_plans
			WHERE organization_id=$1 AND source_host_id=$2 AND vm_id=$3 AND destination_host_id=$4 AND destination_store_id=$5 FOR UPDATE`,
			actor.OrganizationID, host, vm, destination, store).Scan(&managed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if managed {
			return ErrPeerReplicationManaged
		}
		if input.Revision == "" || input.Enabled {
			resource, err := readReplicationVM(ctx, tx, host, vm)
			if err != nil {
				return err
			}
			if err := localReplicationStoreAvailable(ctx, tx, actor.OrganizationID, host, resource, input.SourceStoreID); err != nil {
				return err
			}
			if err := peerReplicationTargetAvailable(ctx, tx, actor.OrganizationID, destination, store, false); err != nil {
				return err
			}
		}
		var id string
		if input.Revision == "" {
			err = tx.QueryRow(ctx, `INSERT INTO peer_replication_plans (organization_id,source_host_id,vm_id,
				destination_host_id,destination_store_id,source_store_id,actor_id,enabled,interval_minutes,rpo_minutes,allow_live)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
				ON CONFLICT DO NOTHING RETURNING id::text`, actor.OrganizationID, host, vm, destination, store,
				input.SourceStoreID, actor.ID, input.Enabled, input.IntervalMinutes, input.RPOMinutes, input.AllowLive).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE peer_replication_plans SET source_store_id=$6,actor_id=$7,enabled=$8,
				interval_minutes=$9,rpo_minutes=$10,allow_live=$11,revision=gen_random_uuid(),last_outcome='',available_at=now(),
				next_run_at=CASE WHEN NOT enabled AND $8 THEN now()
					WHEN interval_minutes<>$9 THEN LEAST(next_run_at,now()+make_interval(mins=>$9)) ELSE next_run_at END
				WHERE organization_id=$1 AND source_host_id=$2 AND vm_id=$3 AND destination_host_id=$4 AND destination_store_id=$5
					AND revision=$12 AND recovery_plan_id IS NULL RETURNING id::text`, actor.OrganizationID, host, vm, destination, store,
				input.SourceStoreID, actor.ID, input.Enabled, input.IntervalMinutes, input.RPOMinutes, input.AllowLive, input.Revision).Scan(&id)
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
			VALUES ($1,$2,$3,'vm.peer-replication.plan',$4)`, actor.OrganizationID, actor.ID, id, outcome); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, peerReplicationPlanSelect+" WHERE p.id=$1", id)
		if err != nil {
			return err
		}
		plan, err = pgx.CollectExactlyOneRow(rows, scanPeerReplicationPlan)
		return err
	})
	return plan, err
}
