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

const (
	OperateBackupTape     = "backup.tape"
	ManageBackupTape      = "backups.tape.manage"
	backupTapeOnHost      = "backup_tape_on_host"
	backupTapeUnconfirmed = "backup_tape_unknown"
)

func (s *Service) SubmitBackupTape(ctx context.Context, actor auth.User, host, id string, input backup.TapeVolumeCommand) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	if !actor.Can(ManageBackupTape) {
		return Job{}, agent.VMError{Code: "backup_tape_permission"}
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ready, replay bool
		err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmBackupTape":true}',
			EXISTS(SELECT 1 FROM jobs WHERE organization_id=$2 AND host_id=$1 AND id=$3 AND kind='backup.tape')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, id).Scan(&ready, &replay)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !ready && !replay {
			return agent.VMError{Code: "backup_tape_unavailable"}
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, OperateBackupTape, input)
		return err
	})
	return job, err
}

func (s *Service) BackupTapeHistory(ctx context.Context, organization, host, repository string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, organization, host, OperateBackupTape, repository, "", nil)
}

func (s *Service) ResumeBackupTape(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can(ManageBackupTape) {
		return agent.VMError{Code: "backup_tape_permission"}
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, OperateBackupTape, backupTapeOnHost, ErrConflict)
}

func (s *Service) runBackupTape(ctx context.Context, job Job) (*backup.TapeVolumeResult, error) {
	var input backup.TapeVolumeCommand
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_tape"}
	}
	if s.operateBackupTape == nil {
		return nil, agent.VMError{Code: "backup_tape_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.operateBackupTape(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: backupTapeUnconfirmed}
		}
		return nil, hostJobPending{backupTapeOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
