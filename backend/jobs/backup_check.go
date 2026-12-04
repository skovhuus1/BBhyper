package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const CheckBackup = "backup.check"
const CheckBackupPermission = "backups.test"
const backupCheckOnHost = "backup_check_on_host"

var ErrBackupCheckBusy = errors.New("a restore check is already queued on this host")

func (s *Service) SubmitBackupCheck(ctx context.Context, actor auth.User, host, id string, input backup.RestoreCheckRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var available, existing bool
		err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmBackupCheck":true}',
			EXISTS(SELECT 1 FROM jobs WHERE organization_id=$2 AND host_id=$1 AND id=$3 AND kind='backup.check')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, id).Scan(&available, &existing)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !available && !existing {
			return ErrPowerUnavailable
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, CheckBackup, input)
		return err
	})
	if backupCheckHostBusy(err) {
		return Job{}, ErrBackupCheckBusy
	}
	return job, err
}

func backupCheckHostBusy(err error) bool {
	var databaseError *pgconn.PgError
	return errors.As(err, &databaseError) && databaseError.Code == "23505" && databaseError.ConstraintName == "jobs_backup_check_active_host"
}

func (s *Service) BackupCheckHistory(ctx context.Context, org, host, repository, point string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, CheckBackup, repository, point, nil)
}

func (s *Service) runBackupCheck(ctx context.Context, job Job) (*backup.RestoreReport, error) {
	var input backup.RestoreCheckRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_check"}
	}
	if s.checkBackup == nil {
		return nil, agent.VMError{Code: "backup_check_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.checkBackup(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_check_unknown"}
		}
		return nil, hostJobPending{backupCheckOnHost}
	case "failed":
		return status.Report, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Report, nil
	}
}
