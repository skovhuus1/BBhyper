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
	"virtualization-platform/storage-engine"
)

const (
	ChangeZFSDataset    = "storage.zfs.dataset.change"
	ChangeZFSPermission = "storage.zfs.manage"
)

var (
	ErrZFSChangeBusy        = errors.New("another ZFS dataset operation is active")
	ErrZFSChangeUnsupported = errors.New("the host agent does not support ZFS dataset operations")
	ErrZFSChangeResume      = errors.New("the ZFS dataset operation is not awaiting recovery")
)

func (s *Service) SubmitZFSChange(ctx context.Context, actor auth.User, hostID, id string, change storage.ZFSChange) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !change.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var supported bool
		err := tx.QueryRow(ctx, `SELECT capabilities @> '{"zfs":{"datasetChanges":true}}'::jsonb
			FROM host_connections WHERE id=$1 AND organization_id=$2`, hostID, actor.OrganizationID).Scan(&supported)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var created bool
		job, created, err = enqueue(ctx, tx, actor, hostID, id, ChangeZFSDataset, change)
		if err == nil && created && !supported {
			return ErrZFSChangeUnsupported
		}
		return err
	})
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && constraint.ConstraintName == "jobs_active_zfs_change" {
		return Job{}, ErrZFSChangeBusy
	}
	return job, err
}

func (s *Service) ResumeZFSChange(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, ChangeZFSDataset).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != "recovery_required" {
			return ErrZFSChangeResume
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,'queued')`, actor.OrganizationID, actor.ID, id, ChangeZFSDataset+".resume")
		return err
	})
}

func (s *Service) runZFSChange(ctx context.Context, job Job) (storage.ZFSChangeResult, error) {
	var change storage.ZFSChange
	if err := json.Unmarshal(job.Request, &change); err != nil || !change.Valid() {
		return storage.ZFSChangeResult{}, agent.VMError{Code: "invalid_zfs_change"}
	}
	if s.changeZFSDataset == nil {
		return storage.ZFSChangeResult{}, agent.VMError{Code: "zfs_change_unsupported"}
	}
	work, cancel := context.WithTimeout(ctx, 43*time.Second)
	defer cancel()
	return s.changeZFSDataset(work, job.OrganizationID, job.HostID, job.ID, change)
}
