package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const (
	localReplicationPlanChanged = "vm_replication_plan_changed"
	localReplicationRevoked     = "vm_replication_authorization_revoked"
	localReplicationHostWaiting = "vm_replication_host_waiting"
)

func (s *Service) RunLocalReplicationPlans(ctx context.Context, log *slog.Logger) {
	runReplicationPlans(ctx, log, "process local replication plans", s.startLocalReplicationPlan)
}

func runReplicationPlans(ctx context.Context, log *slog.Logger, operation string, start func(context.Context) (bool, error)) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		processed, err := start(work)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error(operation, "error", err.Error())
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) startLocalReplicationPlan(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var request preparedLocalReplication
		var actor auth.User
		var host, failedBase string
		var allowLive bool
		err := tx.QueryRow(ctx, `SELECT p.id::text,p.revision::text,p.host_id::text,p.vm_id::text,
			COALESCE(p.destination_pool_guid,''),COALESCE(p.destination_store_id::text,''),
			p.actor_id::text,p.organization_id::text,p.allow_live,
			COALESCE(CASE WHEN j.error_code='vm_replication_base' THEN j.request#>>'{base,operationId}' END,'')
			FROM local_replication_plans p
			LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id
			WHERE p.enabled AND p.next_run_at<=now() AND p.available_at<=now()
				AND COALESCE(j.status,'') NOT IN ('queued','running','retrying','recovery_required')
			ORDER BY p.next_run_at,p.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`).Scan(&request.PlanID, &request.PlanRevision,
			&host, &request.VMID, &request.DestinationPoolGUID, &request.DestinationStoreID, &actor.ID, &actor.OrganizationID, &allowLive, &failedBase)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, ReplicateLocalDiskPermission)
		if err != nil {
			return err
		}
		if !allowed {
			_, err := tx.Exec(ctx, `UPDATE local_replication_plans SET enabled=false,revision=gen_random_uuid(),last_outcome=$2
				WHERE id=$1`, request.PlanID, localReplicationRevoked)
			return err
		}
		jobID, wait, err := queueScheduledLocalReplication(ctx, tx, actor, host, request, allowLive, failedBase)
		if err != nil {
			return err
		}
		if wait != "" {
			_, err := tx.Exec(ctx, `UPDATE local_replication_plans SET available_at=now()+interval '1 minute',last_outcome=$2
				WHERE id=$1`, request.PlanID, wait)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE local_replication_plans SET next_run_at=now()+make_interval(mins=>interval_minutes),
			available_at=now(),last_outcome='queued',last_job_id=$2 WHERE id=$1`, request.PlanID, jobID)
		return err
	})
	return processed, err
}

func queueScheduledLocalReplication(ctx context.Context, tx pgx.Tx, actor auth.User, host string,
	request preparedLocalReplication, allowLive bool, failedBase string,
) (string, string, error) {
	if !request.validDestination() {
		return "", compute.LocalReplicationUnavailable, nil
	}
	var vm agent.Resource
	var hostAllowsLive bool
	err := tx.QueryRow(ctx, `SELECT r.observed_state, h.capabilities @> '{"vmLiveQcow2Replication":true}'
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.id=$1 AND h.organization_id=$2 AND h.status='reachable'
			AND h.capabilities @> jsonb_build_object($4::text,true) AND h.last_contact>=now()-interval '2 minutes'
			AND r.kind='vm' AND r.external_id=$3 AND r.present AND r.observation_valid
			AND r.observed_at>=now()-interval '2 minutes'
		FOR UPDATE OF r SKIP LOCKED`, host, actor.OrganizationID, request.VMID, request.capability()).Scan(&vm, &hostAllowsLive)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !compute.ValidMediaDigest(vm.ConfigurationRevision) {
		return "", localReplicationHostWaiting, nil
	}
	if err != nil {
		return "", "", err
	}
	request.Revision = vm.ConfigurationRevision
	request.Live = allowLive && hostAllowsLive && vm.QCOW2LiveEligible && vm.Status == "running" && !vm.Paused
	jobID := compute.NewID()
	request.ReplicaID = jobID
	if err := prepareObservedLocalReplication(ctx, tx, actor.OrganizationID, host, vm, &request); err != nil {
		var failure agent.VMError
		if errors.As(err, &failure) {
			return "", failure.Code, nil
		}
		return "", "", err
	}
	if request.Base != nil && request.Base.OperationID == failedBase {
		return "", compute.LocalReplicationBaseMissing, nil
	}
	err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
		_, err := enqueueVMChange(ctx, savepoint, actor, host, jobID, request.VMID, ReplicateLocalDisk, request)
		return err
	})
	if errors.Is(err, ErrPowerBusy) {
		return "", "vm_power_busy", nil
	}
	return jobID, "", err
}

func (s *Service) checkLocalReplicationPlan(ctx context.Context, job Job, request preparedLocalReplication) error {
	var enabled bool
	err := s.db.QueryRow(ctx, `SELECT enabled FROM local_replication_plans WHERE id=$1 AND organization_id=$2
		AND host_id=$3 AND vm_id=$4 AND destination_pool_guid IS NOT DISTINCT FROM NULLIF($5,'')
		AND destination_store_id IS NOT DISTINCT FROM NULLIF($9,'')::uuid AND actor_id=$6 AND revision=$7 AND last_job_id=$8
		AND (NOT $10::boolean OR allow_live)`,
		request.PlanID, job.OrganizationID, job.HostID, request.VMID, request.DestinationPoolGUID, job.ActorID,
		request.PlanRevision, job.ID, request.DestinationStoreID, request.Live).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !enabled {
		return agent.VMError{Code: localReplicationPlanChanged}
	}
	if err != nil {
		return err
	}
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, ReplicateLocalDiskPermission)
	if err == nil && !allowed {
		return agent.VMError{Code: localReplicationRevoked}
	}
	return err
}
