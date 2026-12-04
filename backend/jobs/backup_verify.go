package jobs

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const VerifyBackup = "backup.verify"
const VerifyBackupPermission = "backups.verify"
const backupVerifyOnHost = "backup_verify_on_host"

func (s *Service) SubmitBackupVerification(ctx context.Context, actor auth.User, host, id string, input backup.VerificationRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, VerifyBackup, input)
		if err != nil || !created || !input.Offsite {
			return err
		}
		var available bool
		if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmBackupOffsiteVerify":true}' FROM host_connections
			WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID).Scan(&available); err != nil {
			return err
		}
		if !available {
			return agent.VMError{Code: "backup_verify_unavailable"}
		}
		return nil
	})
	return job, err
}

func (s *Service) BackupVerificationHistory(ctx context.Context, org, host, repository, point string, offsite bool) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, VerifyBackup, repository, point, &offsite)
}

func (s *Service) backupHistory(ctx context.Context, org, host, kind, repository, point string, offsite *bool) ([]Job, error) {
	rows, err := s.db.Query(ctx, "SELECT "+columns+" FROM jobs WHERE organization_id=$1 AND host_id=$2 AND kind=$3 "+
		"AND request->>'repositoryId'=$4 AND ($5='' OR request->>'pointId'=$5) "+
		"AND ($6::boolean IS NULL OR COALESCE(request->'offsite','false'::jsonb)=to_jsonb($6::boolean)) ORDER BY created_at DESC,id LIMIT 20",
		org, host, kind, repository, point, offsite)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) runBackupVerification(ctx context.Context, job Job) (*backup.VerificationReceipt, error) {
	var input backup.VerificationRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_verification"}
	}
	if s.verifyBackup == nil {
		return nil, agent.VMError{Code: "backup_verify_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.verifyBackup(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_verify_timeout"}
		}
		return nil, hostJobPending{backupVerifyOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
