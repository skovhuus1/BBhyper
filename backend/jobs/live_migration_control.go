package jobs

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const (
	liveMigrationCancelCutover     = "live_migration_cancel_cutover"
	liveMigrationCancelUnconfirmed = "live_migration_cancel_unconfirmed"
)

var (
	ErrLiveMigrationCancelCutover   = errors.New("the live migration has already entered cutover")
	ErrLiveMigrationCannotCancel    = errors.New("the live migration is no longer active")
	errLiveMigrationCancelRequested = errors.New("live migration cancellation requested")
	errLiveMigrationCanceled        = errors.New("the live migration was canceled")
)

func (s *Service) CancelLiveMigration(ctx context.Context, actor auth.User, id string) error {
	if s.liveMigration == nil {
		return ErrLiveMigrationUnavailable
	}
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status, phase string
		var started, requested, rejected bool
		err := tx.QueryRow(ctx, `SELECT status,COALESCE(live_migration_checkpoint->>'phase',''),started_at IS NOT NULL,
			live_migration_cancel_requested,EXISTS(SELECT 1 FROM job_events WHERE job_id=jobs.id AND status='cancel_rejected')
			FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`, id, actor.OrganizationID, LiveMigrateVM).
			Scan(&status, &phase, &started, &requested, &rejected)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status == "canceled":
			return nil
		case rejected || slices.Index(liveMigrationFlowStages[:], phase) >= slices.Index(liveMigrationFlowStages[:], liveMigrationCutover):
			return ErrLiveMigrationCancelCutover
		case status == "completed" || status == "failed" || !slices.Contains(liveMigrationFlowStages[:], phase):
			return ErrLiveMigrationCannotCancel
		case requested:
			return nil
		}
		// A queued job with no previous worker cannot have a reservation.
		// The row lock excludes claiming it while this disposition is saved.
		if status == "queued" && !started && phase == "" {
			if _, err := tx.Exec(ctx, `UPDATE jobs SET status='canceled',error_code='',finished_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
			if err := event(ctx, tx, id, "canceled", ""); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE jobs SET live_migration_cancel_requested=true,
				status=CASE WHEN status='running' THEN status ELSE 'queued' END,
				finished_at=NULL,available_at=now(),attempts=CASE WHEN status='running' THEN attempts ELSE 0 END WHERE id=$1`, id); err != nil {
				return err
			}
			if err := event(ctx, tx, id, "cancel_requested", ""); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.host.live_migrate.cancel','requested')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

func (s *Service) checkLiveMigrationCancellation(ctx context.Context, job Job, lease string) error {
	var requested bool
	err := s.db.QueryRow(ctx, `SELECT live_migration_cancel_requested FROM jobs WHERE id=$1 AND organization_id=$2
		AND kind=$3 AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp()`,
		job.ID, job.OrganizationID, LiveMigrateVM, lease).Scan(&requested)
	if errors.Is(err, pgx.ErrNoRows) {
		return errLiveMigrationLeaseLost
	}
	if err != nil {
		return err
	}
	if requested {
		return errLiveMigrationCancelRequested
	}
	return nil
}

func (s *Service) rejectLiveMigrationCancellation(ctx context.Context, job Job, lease string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET live_migration_cancel_requested=false WHERE id=$1 AND organization_id=$2
			AND kind=$3 AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp() AND live_migration_cancel_requested`,
			job.ID, job.OrganizationID, LiveMigrateVM, lease)
		if err != nil {
			return err
		}
		if change.RowsAffected() == 0 {
			return errLiveMigrationLeaseLost
		}
		return event(ctx, tx, job.ID, "cancel_rejected", liveMigrationCancelCutover)
	})
}

// Requeue a request that arrived while an in-flight host call was failing.
// This transition and terminal result recording share the same job lock.
func requeueLiveMigrationCancellation(ctx context.Context, tx pgx.Tx, job Job, lease string) (bool, error) {
	var requested bool
	err := tx.QueryRow(ctx, `SELECT live_migration_cancel_requested FROM jobs WHERE id=$1 AND organization_id=$2
		AND kind=$3 AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp() FOR UPDATE`,
		job.ID, job.OrganizationID, LiveMigrateVM, lease).Scan(&requested)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || !requested {
		return false, err
	}
	change, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,
		available_at=now(),lease_token=NULL,lease_until=NULL WHERE id=$1 AND organization_id=$2 AND kind=$3
		AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp() AND live_migration_cancel_requested`,
		job.ID, job.OrganizationID, LiveMigrateVM, lease)
	return err == nil && change.RowsAffected() == 1, err
}
