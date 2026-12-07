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

const RestoreBackupDisk = "backup.restore-disk"

func (s *Service) SubmitBackupDiskRestore(ctx context.Context, actor auth.User, host, id string, input backup.DiskRestoreRequest) (Job, error) {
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
		job, created, err = enqueue(ctx, tx, actor, host, id, RestoreBackupDisk, input)
		if err != nil || !created {
			return err
		}
		var available bool
		err = tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"backupDiskRestore":true}'
			AND ($3='' OR capabilities @> '{"backupDiskRestoreStorage":true}')
			AND (NOT $4 OR capabilities @> '{"backupDiskRestoreOffsite":true}')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, input.StorageID, input.Offsite).Scan(&available)
		if err != nil {
			return err
		}
		if !available {
			return ErrPowerUnavailable
		}
		return nil
	})
	return job, err
}

func (s *Service) BackupDiskRestoreHistory(ctx context.Context, org, host, repository, point string, offsite bool) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, RestoreBackupDisk, repository, point, &offsite)
}

func (s *Service) runBackupDiskRestore(ctx context.Context, job Job) (*backup.DiskRestoreReceipt, error) {
	var input backup.DiskRestoreRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_disk_restore"}
	}
	if s.restoreBackupDisk == nil {
		return nil, agent.VMError{Code: "backup_disk_restore_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.restoreBackupDisk(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_restore_timeout"}
		}
		return nil, hostJobPending{backupRestoreOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
