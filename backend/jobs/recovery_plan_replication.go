package jobs

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrRecoveryReplicationConflict = errors.New("another schedule already controls a recovery destination")

type RecoveryPlanReplication struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"intervalMinutes"`
	AllowLive       bool `json:"allowLive,omitempty"`
}

func (input RecoveryPlanInput) replicationEnabled() bool {
	return input.Replication != nil && input.Replication.Enabled
}

func syncRecoveryReplication(ctx context.Context, tx pgx.Tx, actor auth.User, planID string, input RecoveryPlanInput) error {
	if !input.replicationEnabled() {
		var managed bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM peer_replication_plans
			WHERE organization_id=$1 AND recovery_plan_id=$2)`, actor.OrganizationID, planID).Scan(&managed)
		if err != nil || !managed {
			return err
		}
	}
	allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, ReplicatePeerDiskPermission)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrPeerReplicationPermission
	}
	managed := make([]string, 0, len(input.VMs))
	if input.replicationEnabled() {
		members := slices.Clone(input.VMs)
		slices.SortFunc(members, func(a, b RecoveryPlanVM) int {
			return cmp.Compare(a.SourceHostID+a.VMID+a.DestinationHostID+a.DestinationStoreID,
				b.SourceHostID+b.VMID+b.DestinationHostID+b.DestinationStoreID)
		})
		for _, vm := range members {
			id, err := saveRecoveryReplicationMember(ctx, tx, actor, planID, vm, *input.Replication, input.RPOSeconds)
			if err != nil {
				return err
			}
			managed = append(managed, id)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE peer_replication_plans SET enabled=false,recovery_plan_id=NULL,recovery_rpo_seconds=NULL,
		revision=gen_random_uuid(),last_outcome=''
		WHERE organization_id=$1 AND recovery_plan_id=$2 AND NOT(id::text=ANY($3::text[]))`, actor.OrganizationID, planID, managed)
	return err
}

func saveRecoveryReplicationMember(ctx context.Context, tx pgx.Tx, actor auth.User, planID string, vm RecoveryPlanVM,
	input RecoveryPlanReplication, rpoSeconds int,
) (string, error) {
	var id, owner, source string
	var enabled, allowLive bool
	var interval int
	var rpo *int64
	err := tx.QueryRow(ctx, `SELECT id::text,COALESCE(recovery_plan_id::text,''),source_store_id::text,
		enabled,allow_live,interval_minutes,recovery_rpo_seconds FROM peer_replication_plans
		WHERE organization_id=$1 AND source_host_id=$2 AND vm_id=$3 AND destination_host_id=$4 AND destination_store_id=$5 FOR UPDATE`,
		actor.OrganizationID, vm.SourceHostID, vm.VMID, vm.DestinationHostID, vm.DestinationStoreID).
		Scan(&id, &owner, &source, &enabled, &allowLive, &interval, &rpo)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if (owner != "" && owner != planID) || (owner == "" && enabled) {
		return "", ErrRecoveryReplicationConflict
	}
	if owner == planID && enabled && source == vm.SourceStoreID && interval == input.IntervalMinutes &&
		allowLive == input.AllowLive && rpo != nil && *rpo == int64(rpoSeconds) {
		return id, nil
	}
	if !enabled || source != vm.SourceStoreID {
		resource, err := readReplicationVM(ctx, tx, vm.SourceHostID, vm.VMID)
		if err != nil {
			return "", err
		}
		if err := localReplicationStoreAvailable(ctx, tx, actor.OrganizationID, vm.SourceHostID, resource, vm.SourceStoreID); err != nil {
			return "", err
		}
		if err := peerReplicationTargetAvailable(ctx, tx, actor.OrganizationID, vm.DestinationHostID, vm.DestinationStoreID, false); err != nil {
			return "", err
		}
	}
	rpoMinutes := min(525600, (rpoSeconds+59)/60)
	if id == "" {
		err := tx.QueryRow(ctx, `INSERT INTO peer_replication_plans(organization_id,source_host_id,vm_id,
			destination_host_id,destination_store_id,source_store_id,actor_id,enabled,interval_minutes,rpo_minutes,allow_live,
			recovery_plan_id,recovery_rpo_seconds)
			VALUES ($1,$2,$3,$4,$5,$6,$7,true,$8,$9,$10,$11,$12)
			ON CONFLICT DO NOTHING RETURNING id::text`, actor.OrganizationID, vm.SourceHostID, vm.VMID, vm.DestinationHostID,
			vm.DestinationStoreID, vm.SourceStoreID, actor.ID, input.IntervalMinutes, rpoMinutes, input.AllowLive, planID, rpoSeconds).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrRecoveryReplicationConflict
		}
		return id, err
	}
	_, err = tx.Exec(ctx, `UPDATE peer_replication_plans SET source_store_id=$2,actor_id=$3,enabled=true,
		interval_minutes=$4,rpo_minutes=$5,allow_live=$6,recovery_plan_id=$7,recovery_rpo_seconds=$8,
		revision=gen_random_uuid(),last_outcome='',available_at=now(),
		next_run_at=CASE WHEN NOT enabled OR source_store_id<>$2 THEN now()
			WHEN interval_minutes<>$4 THEN LEAST(next_run_at,now()+make_interval(mins=>$4)) ELSE next_run_at END
		WHERE id=$1`, id, vm.SourceStoreID, actor.ID, input.IntervalMinutes, rpoMinutes, input.AllowLive, planID, rpoSeconds)
	return id, err
}

func (s *Service) RecoveryReplicationSchedules(ctx context.Context, organization, id string) ([]PeerReplicationPlan, error) {
	if !agent.ValidID(id) {
		return nil, ErrInvalid
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM recovery_plans WHERE organization_id=$1 AND id=$2)`, organization, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, peerReplicationPlanSelect+
		" WHERE p.organization_id=$1 AND p.recovery_plan_id=$2 ORDER BY p.vm_id,p.destination_host_id,p.destination_store_id", organization, id)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]PeerReplicationPlan, 0), rows, scanPeerReplicationPlan)
}
