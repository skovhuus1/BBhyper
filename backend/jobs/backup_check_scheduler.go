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

type backupCatalogLookup func(context.Context, string, string, backup.CatalogQuery) (backup.Catalog, error)

type claimedBackupCheckSchedule struct {
	id, organization, host, repository, vm, owner, lease string
	settings                                             backup.RestoreCheckSettings
	ready, authorized                                    bool
}

const activeBackupCheckOwner = `EXISTS(SELECT 1 FROM users u
	JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
	JOIN role_permissions rp ON rp.role_id=ra.role_id AND rp.permission_id='backups.test'
	WHERE u.id=s.actor_id AND u.organization_id=s.organization_id AND u.disabled_at IS NULL)`

func (s *Service) RunBackupCheckSchedules(ctx context.Context, log *slog.Logger, catalog backupCatalogLookup) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 22*time.Second)
		processed, err := s.processNextBackupCheckSchedule(work, catalog)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("process backup check schedule", "error", err.Error())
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

func (s *Service) processNextBackupCheckSchedule(ctx context.Context, catalog backupCatalogLookup) (bool, error) {
	var claim claimedBackupCheckSchedule
	err := s.db.QueryRow(ctx, `WITH candidate AS (
		SELECT id FROM backup_check_schedules
		WHERE enabled AND next_run_at<=now() AND available_at<=now() AND (lease_until IS NULL OR lease_until<=now())
		ORDER BY next_run_at,available_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	)
	UPDATE backup_check_schedules s SET lease_token=gen_random_uuid(),lease_until=now()+interval '30 seconds'
	FROM candidate c,host_connections h WHERE s.id=c.id AND h.id=s.host_id
	RETURNING s.id::text,s.organization_id::text,s.host_id::text,s.repository_id::text,s.vm_id::text,s.actor_id::text,s.lease_token::text,s.options,
		h.status='reachable' AND h.capabilities @> '{"vmBackupCheckSchedule":true}',`+activeBackupCheckOwner).
		Scan(&claim.id, &claim.organization, &claim.host, &claim.repository, &claim.vm, &claim.owner, &claim.lease, &claim.settings, &claim.ready, &claim.authorized)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var point *backup.PointSummary
	var outcome string
	switch {
	case !claim.authorized:
		outcome = "authorization_revoked"
	case !claim.ready:
		outcome = "host_unavailable"
	default:
		query := backup.CatalogQuery{RepositoryID: claim.repository, VMID: claim.vm, Limit: 1}
		work, cancel := context.WithTimeout(ctx, 12*time.Second)
		result, err := catalog(work, claim.organization, claim.host, query)
		cancel()
		var failure agent.VMError
		switch {
		case errors.As(err, &failure) && (failure.Code == "backup_repository_unavailable" || failure.Code == "backup_catalog_missing"):
			outcome = "repository_unavailable"
		case err != nil || !result.Valid(query):
			outcome = "lookup_failed"
		case len(result.Points) == 0:
			outcome = "no_backup"
		default:
			point = &result.Points[0]
		}
	}
	err = s.finishBackupCheckSchedule(ctx, claim, point, outcome)
	if backupCheckHostBusy(err) {
		err = s.finishBackupCheckSchedule(ctx, claim, nil, "host_busy")
	}
	return true, err
}

func (s *Service) finishBackupCheckSchedule(ctx context.Context, claim claimedBackupCheckSchedule, point *backup.PointSummary, outcome string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var next, now time.Time
		var hours uint16
		var authorized bool
		err := tx.QueryRow(ctx, `SELECT s.next_run_at,now(),s.interval_hours,`+activeBackupCheckOwner+`
			FROM backup_check_schedules s WHERE s.id=$1 AND s.lease_token=$2 AND s.lease_until>now() AND s.enabled FOR UPDATE`,
			claim.id, claim.lease).Scan(&next, &now, &hours, &authorized)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !authorized {
			_, err := tx.Exec(ctx, `UPDATE backup_check_schedules SET enabled=false,revision=gen_random_uuid(),
				lease_token=NULL,lease_until=NULL,last_outcome='authorization_revoked' WHERE id=$1`, claim.id)
			return err
		}
		jobID := ""
		if point != nil {
			jobID, outcome, err = queueScheduledBackupCheck(ctx, tx, claim, *point)
			if err != nil {
				return err
			}
		}
		switch outcome {
		case "queued", "no_backup", "already_checked":
			interval := time.Duration(hours) * time.Hour
			next = next.Add((now.Sub(next)/interval + 1) * interval)
		default:
			now = now.Add(time.Minute)
		}
		_, err = tx.Exec(ctx, `UPDATE backup_check_schedules SET next_run_at=$2,available_at=$3,
			lease_token=NULL,lease_until=NULL,last_outcome=$4,last_job_id=COALESCE(NULLIF($5,'')::uuid,last_job_id)
			WHERE id=$1`, claim.id, next, now, outcome, jobID)
		return err
	})
}

func queueScheduledBackupCheck(ctx context.Context, tx pgx.Tx, claim claimedBackupCheckSchedule, point backup.PointSummary) (string, string, error) {
	var done bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backup_check_schedule_runs
		WHERE schedule_id=$1 AND point_id=$2 AND manifest_sha256=$3)`, claim.id, point.ID, point.ManifestSHA256).Scan(&done)
	if err != nil {
		return "", "", err
	}
	if done {
		return "", "already_checked", nil
	}
	var id string
	if err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		return "", "", err
	}
	actor := auth.User{ID: claim.owner, OrganizationID: claim.organization}
	input := backup.RestoreCheckRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: claim.repository, PointID: point.ID, ManifestSHA256: point.ManifestSHA256,
	}, RestoreCheckSettings: claim.settings}
	if !input.Valid() {
		return "", "", ErrInvalid
	}
	if _, _, err := enqueue(ctx, tx, actor, claim.host, id, CheckBackup, input); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO backup_check_schedule_runs (schedule_id,point_id,manifest_sha256,job_id)
		VALUES ($1,$2,$3,$4)`, claim.id, point.ID, point.ManifestSHA256, id); err != nil {
		return "", "", err
	}
	return id, "queued", nil
}
