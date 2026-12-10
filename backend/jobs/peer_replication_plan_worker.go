package jobs

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func (s *Service) RunPeerReplicationPlans(ctx context.Context, log *slog.Logger) {
	runReplicationPlans(ctx, log, "process peer replication plans", s.startPeerReplicationPlan)
}

func (s *Service) startPeerReplicationPlan(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var request preparedPeerReplication
		var actor auth.User
		var host string
		var allowLive bool
		err := tx.QueryRow(ctx, `SELECT p.id::text,p.revision::text,p.source_host_id::text,p.vm_id::text,
			p.source_store_id::text,p.destination_host_id::text,p.destination_store_id::text,
			p.actor_id::text,p.organization_id::text,p.allow_live
			FROM peer_replication_plans p
			LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id
			WHERE p.enabled AND p.next_run_at<=now() AND p.available_at<=now()
				AND COALESCE(j.status,'') NOT IN ('queued','running','retrying','recovery_required')
			ORDER BY p.next_run_at,p.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`).Scan(&request.PlanID, &request.PlanRevision,
			&host, &request.VMID, &request.SourceStoreID, &request.DestinationHostID, &request.DestinationStoreID,
			&actor.ID, &actor.OrganizationID, &allowLive)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, ReplicatePeerDiskPermission)
		if err != nil {
			return err
		}
		if !allowed {
			_, err = tx.Exec(ctx, `UPDATE peer_replication_plans SET enabled=false,revision=gen_random_uuid(),last_outcome=$2
				WHERE id=$1`, request.PlanID, peerReplicationRevoked)
			return err
		}
		jobID, wait, err := queueScheduledPeerReplication(ctx, tx, actor, host, request, allowLive)
		if err != nil {
			return err
		}
		if wait != "" {
			_, err = tx.Exec(ctx, `UPDATE peer_replication_plans SET available_at=now()+interval '1 minute',last_outcome=$2
				WHERE id=$1`, request.PlanID, wait)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE peer_replication_plans SET next_run_at=now()+make_interval(mins=>interval_minutes),
			available_at=now(),last_outcome='queued',last_job_id=$2 WHERE id=$1`, request.PlanID, jobID)
		return err
	})
	return processed, err
}

func queueScheduledPeerReplication(ctx context.Context, tx pgx.Tx, actor auth.User, host string,
	request preparedPeerReplication, allowLive bool,
) (string, string, error) {
	var vm agent.Resource
	var hostAllowsLive bool
	err := tx.QueryRow(ctx, `SELECT r.observed_state,h.capabilities @> '{"vmLiveQcow2Replication":true}'
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.id=$1 AND h.organization_id=$2 AND h.status='reachable'
			AND h.capabilities @> '{"vmQcow2ReplicaPeer":true}' AND h.last_contact>=now()-interval '2 minutes'
			AND r.kind='vm' AND r.external_id=$3 AND r.present AND r.observation_valid AND r.observed_at>=now()-interval '2 minutes'
		FOR UPDATE OF r SKIP LOCKED`, host, actor.OrganizationID, request.VMID).Scan(&vm, &hostAllowsLive)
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
	if err := prepareObservedPeerReplication(ctx, tx, actor.OrganizationID, host, vm, &request); err != nil {
		var failure agent.VMError
		if errors.As(err, &failure) {
			return "", failure.Code, nil
		}
		return "", "", err
	}
	err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
		_, err := enqueueVMChange(ctx, savepoint, actor, host, jobID, request.VMID, ReplicatePeerDisk, request)
		return err
	})
	if errors.Is(err, ErrPowerBusy) {
		return "", "vm_power_busy", nil
	}
	return jobID, "", err
}

func (s *Service) checkPeerReplicationPlan(ctx context.Context, job Job, request preparedPeerReplication) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return lockPeerReplicationPlan(ctx, tx, job, request)
	})
}

func lockPeerReplicationPlan(ctx context.Context, tx pgx.Tx, job Job, request preparedPeerReplication) error {
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT enabled FROM peer_replication_plans WHERE id=$1 AND organization_id=$2
		AND source_host_id=$3 AND vm_id=$4 AND destination_host_id=$5 AND destination_store_id=$6
		AND source_store_id=$7 AND actor_id=$8 AND revision=$9 AND last_job_id=$10
		AND (NOT $11::boolean OR allow_live) FOR SHARE`,
		request.PlanID, job.OrganizationID, job.HostID, request.VMID, request.DestinationHostID,
		request.DestinationStoreID, request.SourceStoreID, job.ActorID, request.PlanRevision, job.ID, request.Live).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !enabled {
		return agent.VMError{Code: localReplicationPlanChanged}
	}
	return err
}
