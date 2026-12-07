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

const PrepareBackupFiles = "backup.prepare-files"
const backupFilePrepareOnHost = "backup_file_prepare_on_host"

func (s *Service) SubmitBackupFilePreparation(ctx context.Context, actor auth.User, host, id string, input backup.VerificationRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() || !input.Offsite {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, PrepareBackupFiles, input)
		if err != nil || !created {
			return err
		}
		var available bool
		if err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"backupFileRecoveryOffsite":true}'
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID).Scan(&available); err != nil {
			return err
		}
		if !available {
			return ErrPowerUnavailable
		}
		return nil
	})
	return job, err
}

func (s *Service) BackupFilePreparationHistory(ctx context.Context, actor auth.User, host, repository, point string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	rows, err := s.db.Query(ctx, "SELECT "+columns+" FROM jobs WHERE organization_id=$1 AND actor_id=$2 AND host_id=$3 "+
		"AND kind='backup.prepare-files' AND request->>'repositoryId'=$4 AND request->>'pointId'=$5 ORDER BY created_at DESC,id LIMIT 20",
		actor.OrganizationID, actor.ID, host, repository, point)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) RequirePreparedBackupFiles(ctx context.Context, actor auth.User, host, id string, input backup.VerificationRequest) error {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT result FROM jobs WHERE id=$1 AND organization_id=$2 AND actor_id=$3 AND host_id=$4
		AND kind='backup.prepare-files' AND status='completed'`, id, actor.OrganizationID, actor.ID, host).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var receipt backup.FilePreparationReceipt
	now := time.Now()
	if json.Unmarshal(raw, &receipt) != nil || !receipt.Valid(id, input) ||
		receipt.PreparedAt.After(now.Add(2*time.Minute)) || !now.Before(receipt.ExpiresAt) {
		return ErrNotFound
	}
	return nil
}

func (s *Service) runBackupFilePreparation(ctx context.Context, job Job) (*backup.FilePreparationReceipt, error) {
	var input backup.VerificationRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() || !input.Offsite {
		return nil, agent.VMError{Code: "invalid_backup_file_preparation"}
	}
	if s.prepareBackupFiles == nil {
		return nil, agent.VMError{Code: "backup_file_preparation_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.prepareBackupFiles(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_file_preparation_timeout"}
		}
		return nil, hostJobPending{backupFilePrepareOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
