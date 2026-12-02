package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

type BackupCheckScheduleInput struct {
	backup.RestoreCheckSettings
	Revision      string     `json:"revision,omitempty"`
	Enabled       bool       `json:"enabled"`
	IntervalHours uint16     `json:"intervalHours"`
	NextRunAt     *time.Time `json:"nextRunAt,omitempty"`
}

type BackupCheckSchedule struct {
	backup.RestoreCheckSettings
	ID            string    `json:"id"`
	RepositoryID  string    `json:"repositoryId"`
	VMID          string    `json:"vmId"`
	Revision      string    `json:"revision"`
	Enabled       bool      `json:"enabled"`
	IntervalHours uint16    `json:"intervalHours"`
	NextRunAt     time.Time `json:"nextRunAt"`
	LastOutcome   string    `json:"lastOutcome,omitempty"`
	LastJobID     string    `json:"lastJobId,omitempty"`
	LastJobStatus string    `json:"lastJobStatus,omitempty"`
	LastJobError  string    `json:"lastJobError,omitempty"`
}

const backupCheckScheduleColumns = `s.id::text,s.repository_id::text,s.vm_id::text,s.revision::text,s.enabled,s.interval_hours,s.options,
	s.next_run_at,s.last_outcome,COALESCE(j.id::text,''),COALESCE(j.status,''),COALESCE(j.error_code,'')`

func readBackupCheckSchedule(row pgx.CollectableRow) (BackupCheckSchedule, error) {
	var schedule BackupCheckSchedule
	err := row.Scan(&schedule.ID, &schedule.RepositoryID, &schedule.VMID, &schedule.Revision, &schedule.Enabled, &schedule.IntervalHours,
		&schedule.RestoreCheckSettings, &schedule.NextRunAt, &schedule.LastOutcome,
		&schedule.LastJobID, &schedule.LastJobStatus, &schedule.LastJobError)
	return schedule, err
}

func (s *Service) BackupCheckSchedules(ctx context.Context, org, host string) ([]BackupCheckSchedule, error) {
	if !agent.ValidID(host) {
		return nil, ErrInvalid
	}
	var result []BackupCheckSchedule
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, org, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+backupCheckScheduleColumns+`
			FROM backup_check_schedules s LEFT JOIN jobs j ON j.id=s.last_job_id
			WHERE s.organization_id=$1 AND s.host_id=$2 ORDER BY s.repository_id,s.vm_id`, org, host)
		if err != nil {
			return err
		}
		result, err = pgx.AppendRows(make([]BackupCheckSchedule, 0), rows, readBackupCheckSchedule)
		return err
	})
	return result, err
}

func (s *Service) SaveBackupCheckSchedule(ctx context.Context, actor auth.User, host, repository, vm string, input BackupCheckScheduleInput) (BackupCheckSchedule, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !agent.ValidID(vm) ||
		(input.Revision != "" && !agent.ValidID(input.Revision)) || input.IntervalHours == 0 || input.IntervalHours > 744 ||
		(input.NextRunAt != nil && (input.NextRunAt.IsZero() || input.NextRunAt.Year() < 2000 || input.NextRunAt.Year() > 9998)) ||
		!input.RestoreCheckSettings.Valid() {
		return BackupCheckSchedule{}, ErrInvalid
	}
	var schedule BackupCheckSchedule
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var id string
		var err error
		if input.Revision == "" {
			err = tx.QueryRow(ctx, `INSERT INTO backup_check_schedules
				(organization_id,host_id,repository_id,vm_id,actor_id,enabled,interval_hours,options,next_run_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,GREATEST($9::timestamptz,now()))
				ON CONFLICT (organization_id,host_id,repository_id,vm_id) DO NOTHING RETURNING id::text`,
				actor.OrganizationID, host, repository, vm, actor.ID, input.Enabled, input.IntervalHours, input.RestoreCheckSettings, input.NextRunAt).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE backup_check_schedules SET actor_id=$5,enabled=$6,interval_hours=$7,options=$8,
				next_run_at=CASE WHEN $9::timestamptz IS NULL THEN next_run_at ELSE GREATEST($9,now()) END,
				revision=gen_random_uuid(),available_at=now(),lease_token=NULL,lease_until=NULL
				WHERE organization_id=$1 AND host_id=$2 AND repository_id=$3 AND vm_id=$4 AND revision=$10 RETURNING id::text`,
				actor.OrganizationID, host, repository, vm, actor.ID, input.Enabled, input.IntervalHours, input.RestoreCheckSettings, input.NextRunAt, input.Revision).Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		result := "paused"
		if input.Enabled {
			result = "enabled"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'backup.check.schedule',$4)`, actor.OrganizationID, actor.ID, id, result); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+backupCheckScheduleColumns+`
			FROM backup_check_schedules s LEFT JOIN jobs j ON j.id=s.last_job_id WHERE s.id=$1`, id)
		if err != nil {
			return err
		}
		schedule, err = pgx.CollectExactlyOneRow(rows, readBackupCheckSchedule)
		return err
	})
	return schedule, err
}
