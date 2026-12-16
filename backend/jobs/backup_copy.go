package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const CopyBackup = "backup.copy"
const CopyBackupPermission = "backups.copy"
const backupCopyOnHost = "backup_copy_on_host"

func (s *Service) SubmitBackupCopy(ctx context.Context, actor auth.User, host, id string, input backup.CopyRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ready, replay bool
		err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmBackupCopy":true}',
			EXISTS(SELECT 1 FROM jobs WHERE organization_id=$2 AND host_id=$1 AND id=$3 AND kind='backup.copy')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, id).Scan(&ready, &replay)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !ready && !replay {
			return ErrPowerUnavailable
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, CopyBackup, input)
		return err
	})
	return job, err
}

func (s *Service) BackupCopyHistory(ctx context.Context, org, host, repository, point string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, CopyBackup, repository, point, nil)
}

func (s *Service) runBackupCopy(ctx context.Context, job Job) (*backup.CopyReceipt, error) {
	var input backup.CopyRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_copy"}
	}
	if s.copyBackup == nil {
		return nil, agent.VMError{Code: "backup_copy_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	expired := job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute
	status, err := s.copyBackup(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		// After acknowledgement the detached unit owns this copy. Poll its
		// journal with the original ID, even if several connections are lost.
		if job.Phase == backupCopyOnHost && job.StartedAt != nil && proxyDisconnected(err) {
			if expired {
				return nil, agent.VMError{Code: "backup_copy_unknown"}
			}
			return nil, hostJobPending{backupCopyOnHost}
		}
		return nil, err
	}
	if !status.Valid(input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if expired {
			return nil, agent.VMError{Code: "backup_copy_unknown"}
		}
		return nil, hostJobPending{backupCopyOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}

func proxyDisconnected(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
