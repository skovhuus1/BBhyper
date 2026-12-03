package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const storageBalanceChanged = "vm_storage_balance_changed"

// Match the assigned revision for placement, but require the policy's current
// owner to keep automatic balancing enabled and authorized.
const storageBalancePressure = `
	FROM host_resources r
	JOIN host_connections h ON h.id=r.host_id
	JOIN vm_storage_policies p ON p.organization_id=h.organization_id
	    AND p.id::text=r.observed_state#>>'{storagePolicy,id}'
	JOIN vm_storage_policy_revisions assigned ON assigned.policy_id=p.id
	    AND assigned.revision::text=r.observed_state#>>'{storagePolicy,revision}'
	JOIN LATERAL jsonb_array_elements(h.capabilities#>'{zfs,pools}') source
	    ON source->>'guid'=r.observed_state->>'systemDiskZfsPoolGuid'
	WHERE p.archived_at IS NULL AND p.balancing_actor IS NOT NULL
	    AND h.status='reachable' AND h.last_contact>=now()-interval '2 minutes'
	    AND h.capabilities @> '{"vmStorageMove":true,"zfs":{"state":"available","vmPolicies":true}}'
	    AND r.kind='vm' AND r.present AND r.observation_valid AND r.observed_at>=now()-interval '2 minutes'
	    AND r.observed_state->>'status'='stopped' AND (r.observed_state->>'totalDisk')::bigint>0
	    AND r.observed_state->>'configurationRevision' ~ '^[0-9a-f]{64}$'
	    AND source->>'health'='ONLINE'
	    AND (source->>'vmVolumeAvailableBytes')::numeric < (assigned.requirements->>'minimumFreeGiB')::numeric * 1073741824
	    AND EXISTS (SELECT 1 FROM users owner
	        JOIN role_assignments ra ON ra.user_id=owner.id AND ra.scope_kind='organization' AND ra.scope_id=owner.organization_id
	        JOIN role_permissions rp ON rp.role_id=ra.role_id AND rp.permission_id='vms.storage.move'
	        WHERE owner.id=p.balancing_actor AND owner.organization_id=p.organization_id AND owner.disabled_at IS NULL)
	    AND NOT EXISTS (SELECT 1 FROM host_resources duplicate JOIN host_connections peer ON peer.id=duplicate.host_id
	        WHERE peer.organization_id=h.organization_id AND duplicate.host_id<>r.host_id AND duplicate.kind='vm'
	        AND duplicate.external_id=r.external_id AND duplicate.present)`

func (s *Service) RunStorageBalancing(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		queued, err := s.scheduleStorageBalance(work)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("schedule VM storage balancing", "error", err.Error())
		}
		if queued && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) scheduleStorageBalance(ctx context.Context) (bool, error) {
	var queued bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var actor auth.User
		var host string
		var input preparedStorageMove
		err := tx.QueryRow(ctx, `SELECT h.organization_id::text,h.id::text,p.balancing_actor::text,p.revision,
			r.external_id,r.observed_state->>'configurationRevision' `+storageBalancePressure+`
			AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.host_id=h.id AND j.status IN ('queued','running','retrying')
			    AND (j.request->>'vmId'=r.external_id OR (j.kind='vm.storage.move' AND (j.request ? 'automaticPolicyRevision'))
			        OR (j.kind IN ('vm.create','vm.create-with-media','backup.restore') AND j.id::text=r.external_id)))
			AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.host_id=h.id AND j.kind='vm.storage.move'
			    AND j.request->>'vmId'=r.external_id AND (j.status='recovery_required' OR (
			        (j.request ? 'automaticPolicyRevision') AND j.request->>'automaticPolicyRevision'=p.revision::text
			        AND j.request->>'revision'=r.observed_state->>'configurationRevision'
			        AND j.error_code<>'vm_storage_balance_changed')))
			ORDER BY (source->>'vmVolumeAvailableBytes')::numeric - (assigned.requirements->>'minimumFreeGiB')::numeric * 1073741824,
			    (r.observed_state->>'diskAllocatedBytes')::bigint DESC NULLS LAST,r.id
			LIMIT 1 FOR UPDATE OF h,r SKIP LOCKED FOR SHARE OF p SKIP LOCKED`).Scan(
			&actor.OrganizationID, &host, &actor.ID, &input.AutomaticPolicyRevision, &input.VMID, &input.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !compute.ValidMediaDigest(input.Revision) || !agent.ValidID(input.VMID) {
			return agent.ErrProtocol
		}
		if err := prepareStorageMove(ctx, tx, actor.OrganizationID, host, &input); err != nil {
			return err
		}
		if _, err := enqueueVMChange(ctx, tx, actor, host, compute.NewID(), input.VMID, MoveVMStorage, input); err != nil {
			return err
		}
		queued = true
		return nil
	})
	var conflict *pgconn.PgError
	if errors.Is(err, ErrPowerBusy) || (errors.As(err, &conflict) && conflict.ConstraintName == "jobs_active_automatic_storage_move") {
		return false, nil
	}
	return queued && err == nil, err
}

func checkAutomaticStorageMove(ctx context.Context, tx pgx.Tx, job Job, input preparedStorageMove) error {
	var admitted bool
	err := tx.QueryRow(ctx, `SELECT true `+storageBalancePressure+`
		AND h.id=$1 AND h.organization_id=$2 AND p.balancing_actor=$3 AND p.revision=$4 AND r.external_id=$5
		AND r.observed_state->>'configurationRevision'=$6 AND source->>'guid'=$7
		FOR SHARE OF h,r,p`, job.HostID, job.OrganizationID, job.ActorID, input.AutomaticPolicyRevision,
		input.VMID, input.Revision, input.SourcePoolGUID).Scan(&admitted)
	if errors.Is(err, pgx.ErrNoRows) {
		return agent.VMError{Code: storageBalanceChanged}
	}
	return err
}
