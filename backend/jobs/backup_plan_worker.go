package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (s *Service) RunBackupPlans(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		continued, advanceErr := s.advanceBackupPlanRun(work)
		started, startErr := s.startBackupPlanRun(work)
		cancel()
		if err := errors.Join(advanceErr, startErr); err != nil && ctx.Err() == nil {
			log.Error("process backup plans", "error", err.Error())
		}
		if (continued || started) && advanceErr == nil && startErr == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) startBackupPlanRun(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id, host, repository, vm, expression, checkRepository string
		var selector string
		var scheduled time.Time
		var copyRepositories []string
		var actor auth.User
		var check *backup.RestoreCheckSettings
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT p.id::text,p.host_id::text,p.repository_id::text,p.vm_id::text,p.cron,
			p.actor_id::text,p.organization_id::text,p.restore_check,
			COALESCE(p.copy_repository_ids,array_remove(ARRAY[p.copy_repository_id],NULL))::text[],
			COALESCE(p.restore_check_repository_id::text,''),now(),p.selection_tag,p.next_run_at
			FROM backup_plans p WHERE p.enabled AND p.next_run_at<=now() AND p.available_at<=now()
			AND NOT EXISTS(SELECT 1 FROM backup_plan_runs r WHERE r.plan_id=p.id AND r.status='running')
			ORDER BY p.next_run_at,p.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`).
			Scan(&id, &host, &repository, &vm, &expression, &actor.ID, &actor.OrganizationID, &check, &copyRepositories, &checkRepository, &now, &selector, &scheduled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		authorized, err := backupPlanAuthorized(ctx, tx, actor, check != nil, len(copyRepositories) != 0)
		if err != nil {
			return err
		}
		if !authorized {
			_, err := tx.Exec(ctx, `UPDATE backup_plans SET enabled=false,revision=gen_random_uuid(),
				last_outcome='authorization_revoked' WHERE id=$1`, id)
			return err
		}
		next := nextStoredBackupRun(expression, now)
		if next.IsZero() {
			_, err := tx.Exec(ctx, `UPDATE backup_plans SET enabled=false,revision=gen_random_uuid(),
				last_outcome='invalid_backup_plan' WHERE id=$1`, id)
			return err
		}
		members := []string{vm}
		if selector != "" {
			rows, err := tx.Query(ctx, `SELECT r.external_id FROM host_resources r JOIN vm_tags t ON t.resource_id=r.id
 WHERE r.host_id=$1 AND r.kind='vm' AND r.present AND t.tag=$2 ORDER BY r.external_id`, host, selector)
			if err != nil {
				return err
			}
			members, err = pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
		}
		summary := "queued"
		if len(members) == 0 {
			summary = "empty_selection"
		}
		for _, vm := range members {
			jobID, outcome, err := queuePlanBackup(ctx, tx, actor, host, repository, vm, selector != "")
			if err != nil {
				return err
			}
			if outcome != "queued" {
				summary = outcome
			}
			if selector != "" {
				if _, err := tx.Exec(ctx, `INSERT INTO backup_selections VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid)`, id, scheduled, vm, outcome, jobID); err != nil {
					return err
				}
			}
			switch outcome {
			case "host_unavailable", "vm_power_busy":
				if selector != "" {
					continue
				}
				_, err := tx.Exec(ctx, `UPDATE backup_plans SET available_at=now()+interval '1 minute',last_outcome=$2 WHERE id=$1`, id, outcome)
				return err
			case "queued":
				if _, err := tx.Exec(ctx, `INSERT INTO backup_plan_runs
				(backup_job_id,plan_id,restore_check,copy_repository_id,restore_check_repository_id)
				VALUES ($1,$2,$3,($4::text[]::uuid[])[1],NULLIF($5,'')::uuid)`,
					jobID, id, check, copyRepositories, checkRepository); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO backup_plan_run_copies (backup_job_id,position,repository_id)
				SELECT $1::uuid,position,destination::uuid FROM unnest($2::text[]) WITH ORDINALITY AS targets(destination,position)`,
					jobID, copyRepositories); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, "UPDATE backup_plans SET next_run_at=$2,available_at=now(),last_outcome=$3 WHERE id=$1", id, next, summary)
		return err
	})
	return processed, err
}

func queuePlanBackup(ctx context.Context, tx pgx.Tx, actor auth.User, host, repository, vm string, dynamic bool) (string, string, error) {
	var available, observed, live bool
	var state, revision string
	err := tx.QueryRow(ctx, `SELECT h.status='reachable' AND h.capabilities @> '{"vmBackup":true}',
		h.capabilities @> '{"vmLiveBackup":true}',r.observation_valid,COALESCE(r.observed_state->>'status',''),COALESCE(r.observed_state->>'configurationRevision','')
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.id=$1 AND h.organization_id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present FOR UPDATE OF r`,
		host, actor.OrganizationID, vm).Scan(&available, &live, &observed, &state, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "vm_not_found", nil
	}
	if err != nil {
		return "", "", err
	}
	input := backup.CreationRequest{RepositoryID: repository, VMID: vm, Revision: revision}
	if !available || !observed || !input.Valid() {
		return "", "host_unavailable", nil
	}
	input.Live = state == "running" && dynamic && live
	if state != "stopped" && !input.Live {
		return "", "backup_plan_vm_active", nil
	}
	id := compute.NewID()
	err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
		_, err := enqueueVMChange(ctx, savepoint, actor, host, id, vm, CreateBackup, input)
		return err
	})
	if errors.Is(err, ErrPowerBusy) {
		return "", "vm_power_busy", nil
	}
	return id, "queued", err
}

func (s *Service) advanceBackupPlanRun(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id, host, kind, state, failure, lastCopy, nextCopy, checkRepository string
		var actor auth.User
		var check *backup.RestoreCheckSettings
		var backupInput, backupResult, stepResult json.RawMessage
		err := tx.QueryRow(ctx, `SELECT r.backup_job_id::text,b.organization_id::text,b.host_id::text,b.actor_id::text,
			r.restore_check,j.kind,j.status,j.error_code,b.request,b.result,j.result,
			COALESCE(previous.repository_id::text,''),COALESCE(pending.repository_id::text,''),
			COALESCE(r.restore_check_repository_id::text,final.repository_id::text,'')
			FROM backup_plan_runs r JOIN jobs b ON b.id=r.backup_job_id
			JOIN jobs j ON j.id=COALESCE(r.check_job_id,r.copy_job_id,r.verify_job_id,r.backup_job_id)
			LEFT JOIN backup_plan_run_copies previous ON previous.backup_job_id=r.backup_job_id AND previous.job_id=r.copy_job_id
			LEFT JOIN LATERAL (SELECT repository_id FROM backup_plan_run_copies
				WHERE backup_job_id=r.backup_job_id AND job_id IS NULL ORDER BY position LIMIT 1) pending ON true
			LEFT JOIN LATERAL (SELECT repository_id FROM backup_plan_run_copies
				WHERE backup_job_id=r.backup_job_id ORDER BY position DESC LIMIT 1) final ON true
			WHERE r.status='running' AND r.available_at<=now()
			AND j.status IN ('completed','failed','recovery_required','canceled')
			ORDER BY r.available_at,r.backup_job_id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`).
			Scan(&id, &actor.OrganizationID, &host, &actor.ID, &check, &kind, &state, &failure, &backupInput, &backupResult, &stepResult, &lastCopy, &nextCopy, &checkRepository)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		if state != "completed" {
			if failure == "" {
				failure = "backup_plan_step_failed"
			}
			return finishBackupPlanRun(ctx, tx, id, "failed", failure)
		}
		if kind == CheckBackup {
			return finishBackupPlanRun(ctx, tx, id, "completed", "")
		}
		authorized, err := backupPlanAuthorized(ctx, tx, actor, check != nil, lastCopy != "" || nextCopy != "")
		if err != nil {
			return err
		}
		if !authorized {
			return finishBackupPlanRun(ctx, tx, id, "failed", "authorization_revoked")
		}
		var receipt backup.CreationReceipt
		var expected backup.CreationRequest
		if json.Unmarshal(backupInput, &expected) != nil || json.Unmarshal(backupResult, &receipt) != nil ||
			!(backup.CreationStatus{State: "completed", Receipt: &receipt}).Valid(id, expected) {
			return finishBackupPlanRun(ctx, tx, id, "failed", "backup_plan_step_failed")
		}
		source := backup.VerificationRequest{RepositoryID: receipt.RepositoryID, PointID: receipt.PointID, ManifestSHA256: receipt.ManifestSHA256}
		newJob := compute.NewID()
		switch kind {
		case CreateBackup:
			if _, _, err := enqueue(ctx, tx, actor, host, newJob, VerifyBackup, source); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE backup_plan_runs SET verify_job_id=$2 WHERE backup_job_id=$1", id, newJob)
			return err
		case VerifyBackup:
			var verified backup.VerificationReceipt
			if json.Unmarshal(stepResult, &verified) != nil ||
				!(backup.VerificationStatus{State: "completed", Receipt: &verified}).Valid(source) {
				return finishBackupPlanRun(ctx, tx, id, "failed", "backup_plan_step_failed")
			}
		case CopyBackup:
			input := backup.CopyRequest{VerificationRequest: source, DestinationRepositoryID: lastCopy}
			var copied backup.CopyReceipt
			if json.Unmarshal(stepResult, &copied) != nil || !(backup.CopyStatus{State: "completed", Receipt: &copied}).Valid(input) {
				return finishBackupPlanRun(ctx, tx, id, "failed", "backup_plan_step_failed")
			}
		default:
			return finishBackupPlanRun(ctx, tx, id, "failed", "backup_plan_step_failed")
		}
		if nextCopy != "" {
			input := backup.CopyRequest{VerificationRequest: source, DestinationRepositoryID: nextCopy}
			if _, _, err := enqueue(ctx, tx, actor, host, newJob, CopyBackup, input); err != nil {
				return err
			}
			changed, err := tx.Exec(ctx, `UPDATE backup_plan_run_copies SET job_id=$3
				WHERE backup_job_id=$1 AND repository_id=$2 AND job_id IS NULL`, id, nextCopy, newJob)
			if err != nil {
				return err
			}
			if changed.RowsAffected() != 1 {
				return ErrConflict
			}
			_, err = tx.Exec(ctx, "UPDATE backup_plan_runs SET copy_job_id=$2 WHERE backup_job_id=$1", id, newJob)
			return err
		}
		if check == nil {
			return finishBackupPlanRun(ctx, tx, id, "completed", "")
		}
		if checkRepository != "" {
			source.RepositoryID = checkRepository
		}
		err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
			input := backup.RestoreCheckRequest{VerificationRequest: source, RestoreCheckSettings: *check}
			_, _, err := enqueue(ctx, savepoint, actor, host, newJob, CheckBackup, input)
			return err
		})
		if backupCheckHostBusy(err) {
			_, err := tx.Exec(ctx, `UPDATE backup_plan_runs SET available_at=now()+interval '1 minute' WHERE backup_job_id=$1`, id)
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE backup_plan_runs SET check_job_id=$2 WHERE backup_job_id=$1", id, newJob)
		return err
	})
	return processed, err
}

func finishBackupPlanRun(ctx context.Context, tx pgx.Tx, id, status, failure string) error {
	_, err := tx.Exec(ctx, "UPDATE backup_plan_runs SET status=$2,failure=$3 WHERE backup_job_id=$1", id, status, failure)
	return err
}
