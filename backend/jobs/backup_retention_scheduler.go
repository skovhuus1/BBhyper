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

type retentionPreviewLookup func(context.Context, string, string, backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error)

type retentionClaim struct {
	id, host, repository, lease string
	actor                       auth.User
	policy                      backup.RetentionPolicy
	scheduled, asOf             time.Time
	ready, slotAlreadyRan       bool
}

func (s *Service) RunBackupRetentionPolicies(ctx context.Context, log *slog.Logger, preview retentionPreviewLookup) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 48*time.Second)
		advanced, advanceErr := s.advanceBackupRetentionRun(work)
		started, startErr := s.processNextBackupRetentionPolicy(work, preview)
		cancel()
		if err := errors.Join(advanceErr, startErr); err != nil && ctx.Err() == nil {
			log.Error("process backup retention", "error", err.Error())
		}
		if (advanced || started) && advanceErr == nil && startErr == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) processNextBackupRetentionPolicy(ctx context.Context, preview retentionPreviewLookup) (bool, error) {
	var claim retentionClaim
	var cron string
	err := s.db.QueryRow(ctx, `WITH candidate AS (
		SELECT p.id FROM backup_retention_policies p WHERE p.enabled AND p.next_run_at<=now() AND p.available_at<=now()
		AND (p.lease_until IS NULL OR p.lease_until<=now())
		AND NOT EXISTS(SELECT 1 FROM backup_retention_policy_runs r JOIN backup_retention_policies other ON other.id=r.policy_id
			WHERE other.host_id=p.host_id AND other.repository_id=p.repository_id AND r.status IN ('running','recovery_required'))
		ORDER BY p.next_run_at,p.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED
	)
	UPDATE backup_retention_policies p SET lease_token=gen_random_uuid(),lease_until=now()+interval '60 seconds'
	FROM candidate c,host_connections h WHERE p.id=c.id AND h.id=p.host_id
	RETURNING p.id::text,p.host_id::text,p.repository_id::text,p.lease_token::text,p.actor_id::text,p.organization_id::text,
		p.policy,p.cron,p.next_run_at,now(),h.status='reachable' AND h.capabilities @> '{"vmBackupRetention":true}',
		EXISTS(SELECT 1 FROM backup_retention_policy_runs r WHERE r.policy_id=p.id AND r.scheduled_at=p.next_run_at)`).
		Scan(&claim.id, &claim.host, &claim.repository, &claim.lease, &claim.actor.ID, &claim.actor.OrganizationID,
			&claim.policy, &cron, &claim.scheduled, &claim.asOf, &claim.ready, &claim.slotAlreadyRan)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	allowed, err := organizationPermission(ctx, s.db, claim.actor.OrganizationID, claim.actor.ID, RetainBackupsPermission)
	if err != nil {
		return true, err
	}
	var page backup.RetentionPreviewPage
	outcome := "host_unavailable"
	switch {
	case nextStoredBackupRun(cron, claim.asOf).IsZero():
		outcome = "invalid_backup_retention"
	case claim.slotAlreadyRan:
		outcome = "already_run"
	case allowed && claim.ready:
		query := backup.RetentionPreviewQuery{RepositoryID: claim.repository, Policy: claim.policy, AsOf: claim.asOf.UTC()}
		work, cancel := context.WithTimeout(ctx, 34*time.Second)
		page, err = preview(work, claim.actor.OrganizationID, claim.host, query)
		cancel()
		outcome = retentionPreviewOutcome(query, page, err)
	}
	return true, s.finishBackupRetentionClaim(ctx, claim, page, outcome)
}

func retentionPreviewOutcome(query backup.RetentionPreviewQuery, page backup.RetentionPreviewPage, err error) string {
	if err == nil && page.Valid(query) {
		if page.ExpireCount > 0 {
			return "queued"
		}
		return "nothing_to_expire"
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "backup_retention_busy", "backup_repository_unavailable", "backup_catalog_integrity":
			return failure.Code
		}
	}
	return "backup_retention_unavailable"
}

func (s *Service) finishBackupRetentionClaim(ctx context.Context, claim retentionClaim, page backup.RetentionPreviewPage, outcome string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := lockRetentionRepository(ctx, tx, claim.host, claim.repository); err != nil {
			return err
		}
		var expression string
		var reclaim bool
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT cron,reclaim_blocks,now() FROM backup_retention_policies
			WHERE id=$1 AND lease_token=$2 AND lease_until>now() AND enabled FOR UPDATE`, claim.id, claim.lease).
			Scan(&expression, &reclaim, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		allowed, err := organizationPermission(ctx, tx, claim.actor.OrganizationID, claim.actor.ID, RetainBackupsPermission)
		if err != nil {
			return err
		}
		if !allowed {
			_, err := tx.Exec(ctx, `UPDATE backup_retention_policies SET enabled=false,revision=gen_random_uuid(),
				lease_token=NULL,lease_until=NULL,last_outcome='authorization_revoked' WHERE id=$1`, claim.id)
			return err
		}
		next := nextStoredBackupRun(expression, now)
		if next.IsZero() {
			_, err := tx.Exec(ctx, `UPDATE backup_retention_policies SET enabled=false,revision=gen_random_uuid(),
				lease_token=NULL,lease_until=NULL,last_outcome='invalid_backup_retention' WHERE id=$1`, claim.id)
			return err
		}
		available := now
		if outcome == "queued" {
			queued, err := queueBackupRetentionRun(ctx, tx, claim, page, reclaim)
			if err != nil {
				return err
			}
			if !queued {
				outcome = "backup_retention_busy"
			}
		}
		if outcome != "queued" && outcome != "nothing_to_expire" && outcome != "already_run" {
			next, available = claim.scheduled, now.Add(time.Minute)
		}
		_, err = tx.Exec(ctx, `UPDATE backup_retention_policies SET next_run_at=$2,available_at=$3,
			lease_token=NULL,lease_until=NULL,last_outcome=$4 WHERE id=$1`, claim.id, next, available, outcome)
		return err
	})
}

func queueBackupRetentionRun(ctx context.Context, tx pgx.Tx, claim retentionClaim, page backup.RetentionPreviewPage, reclaim bool) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backup_retention_policy_runs r JOIN backup_retention_policies p ON p.id=r.policy_id
		WHERE p.host_id=$1 AND p.repository_id=$2 AND r.status IN ('running','recovery_required')) OR EXISTS(
		SELECT 1 FROM jobs WHERE host_id=$1 AND kind='backup.retention' AND request->>'repositoryId'=$2::uuid::text
		AND status IN ('queued','running','retrying','recovery_required'))`, claim.host, claim.repository).Scan(&busy)
	if err != nil || busy {
		return false, err
	}
	input := backup.RetentionRequest{RepositoryID: claim.repository, Operation: backup.RetentionApply,
		Run: &backup.RetentionRun{PlanID: page.PlanID, AsOf: page.AsOf.UTC(), Policy: claim.policy}}
	job, err := queueRetentionOperation(ctx, tx, claim.actor, claim.host, input)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO backup_retention_policy_runs (policy_id,scheduled_at,actor_id,expiry_job_id,reclaim_blocks)
		VALUES ($1,$2,$3,$4,$5)`, claim.id, claim.scheduled, claim.actor.ID, job, reclaim)
	return err == nil, err
}

func queueRetentionOperation(ctx context.Context, tx pgx.Tx, actor auth.User, host string, input backup.RetentionRequest) (string, error) {
	if !input.Valid() {
		return "", ErrInvalid
	}
	var id string
	if err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		return "", err
	}
	_, _, err := enqueue(ctx, tx, actor, host, id, RetainBackups, input)
	return id, err
}

func (s *Service) advanceBackupRetentionRun(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var policyID, host, repository, status, failure string
		var actor auth.User
		var scheduled time.Time
		var reclaim, collecting bool
		err := tx.QueryRow(ctx, `SELECT r.policy_id::text,p.host_id::text,p.repository_id::text,p.organization_id::text,r.actor_id::text,
			r.scheduled_at,r.reclaim_blocks,r.collection_job_id IS NOT NULL,j.status,COALESCE(j.error_code,'')
			FROM backup_retention_policy_runs r JOIN backup_retention_policies p ON p.id=r.policy_id
			JOIN jobs j ON j.id=COALESCE(r.collection_job_id,r.expiry_job_id)
			WHERE (r.status='running' AND j.status IN ('completed','failed','canceled','recovery_required'))
			OR (r.status='recovery_required' AND j.status<>'recovery_required')
			ORDER BY r.created_at,r.policy_id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`).
			Scan(&policyID, &host, &repository, &actor.OrganizationID, &actor.ID, &scheduled, &reclaim, &collecting, &status, &failure)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		collection := ""
		switch status {
		case "queued", "running", "retrying":
			status, failure = "running", ""
		case "canceled":
			status = "failed"
		case "completed":
			if reclaim && !collecting {
				allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, RetainBackupsPermission)
				if err != nil {
					return err
				}
				if allowed {
					collection, err = queueRetentionOperation(ctx, tx, actor, host,
						backup.RetentionRequest{RepositoryID: repository, Operation: backup.RetentionCollect})
					if err != nil {
						return err
					}
					status = "running"
				} else {
					status, failure = "failed", "authorization_revoked"
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE backup_retention_policy_runs SET status=$3,failure=$4,
			collection_job_id=COALESCE(NULLIF($5,'')::uuid,collection_job_id),
			finished_at=CASE WHEN $3 IN ('completed','failed') THEN now() END WHERE policy_id=$1 AND scheduled_at=$2`,
			policyID, scheduled, status, failure, collection)
		return err
	})
	return processed, err
}
