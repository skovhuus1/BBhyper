package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const RetainBackups = "backup.retention"
const RetainBackupsPermission = "backups.retention"
const backupRetentionOnHost = "backup_retention_on_host"

func (s *Service) SubmitBackupRetention(ctx context.Context, actor auth.User, host, id string, input backup.RetentionRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	if !actor.Can(RetainBackupsPermission) {
		return Job{}, agent.VMError{Code: "backup_retention_permission"}
	}
	if input.Run != nil {
		run := *input.Run
		run.AsOf = run.AsOf.UTC()
		input.Run = &run
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ready, replay bool
		err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmBackupRetention":true}',
			EXISTS(SELECT 1 FROM jobs WHERE organization_id=$2 AND host_id=$1 AND id=$3 AND kind='backup.retention')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, id).Scan(&ready, &replay)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !ready && !replay {
			return agent.VMError{Code: "backup_retention_unavailable"}
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, RetainBackups, input)
		return err
	})
	return job, err
}

func (s *Service) BackupRetentionHistory(ctx context.Context, organization, host, repository string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, organization, host, RetainBackups, repository, "", nil)
}

func (s *Service) ResumeBackupRetention(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can(RetainBackupsPermission) {
		return agent.VMError{Code: "backup_retention_permission"}
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, RetainBackups, backupRetentionOnHost, ErrConflict)
}

func (s *Service) runBackupRetention(ctx context.Context, job Job) (*backup.RetentionReceipt, error) {
	var input backup.RetentionRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_retention"}
	}
	if s.retainBackups == nil {
		return nil, agent.VMError{Code: "backup_retention_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.retainBackups(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_retention_unknown"}
		}
		return nil, hostJobPending{backupRetentionOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
