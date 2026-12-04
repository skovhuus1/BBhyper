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
	ScrubZFS            = "storage.zfs.scrub"
	CreateZFSPool       = "storage.zfs.pool.create"
	zfsScrubOnHost      = "zfs_scrub_on_host"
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
	return s.submitZFSJob(ctx, actor, hostID, id, ChangeZFSDataset,
		`{"zfs":{"datasetChanges":true}}`, "jobs_active_zfs_change", change)
}

func (s *Service) SubmitZFSScrub(ctx context.Context, actor auth.User, hostID, id, poolGUID string) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !storage.ValidZFSGUID(poolGUID) {
		return Job{}, ErrInvalid
	}
	return s.submitZFSJob(ctx, actor, hostID, id, ScrubZFS,
		`{"zfs":{"scrub":true}}`, "jobs_active_zfs_scrub", agent.ZFSPoolQuery{PoolGUID: poolGUID})
}

func (s *Service) SubmitZFSPoolCreation(ctx context.Context, actor auth.User, hostID, id string, plan storage.ZFSPoolCreatePlan, confirmation string) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !plan.Valid() || confirmation != plan.Name {
		return Job{}, ErrInvalid
	}
	return s.submitZFSJob(ctx, actor, hostID, id, CreateZFSPool,
		`{"zfs":{"poolCreation":true}}`, "jobs_active_zfs_pool_create", plan)
}

func (s *Service) submitZFSJob(ctx context.Context, actor auth.User, hostID, id, kind, capability, activeIndex string, input any) (Job, error) {
	return s.submitHostStorageJob(ctx, actor, hostID, id, kind, capability, activeIndex, input, ErrZFSChangeUnsupported, ErrZFSChangeBusy)
}

func (s *Service) submitHostStorageJob(ctx context.Context, actor auth.User, hostID, id, kind, capability, activeIndex string,
	input any, unavailable, busy error,
) (Job, error) {
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var supported bool
		err := tx.QueryRow(ctx, `SELECT capabilities @> $3::jsonb
			FROM host_connections WHERE id=$1 AND organization_id=$2`, hostID, actor.OrganizationID, capability).Scan(&supported)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var created bool
		job, created, err = enqueue(ctx, tx, actor, hostID, id, kind, input)
		if err == nil && created && !supported {
			return unavailable
		}
		return err
	})
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && constraint.ConstraintName == activeIndex {
		return Job{}, busy
	}
	return job, err
}

func (s *Service) ResumeZFSChange(ctx context.Context, actor auth.User, id string) error {
	return s.resumeZFSJob(ctx, actor, id, ChangeZFSDataset)
}

func (s *Service) ResumeZFSScrub(ctx context.Context, actor auth.User, id string) error {
	return s.resumeZFSJob(ctx, actor, id, ScrubZFS)
}

func (s *Service) ResumeZFSPoolCreation(ctx context.Context, actor auth.User, id string) error {
	return s.resumeZFSJob(ctx, actor, id, CreateZFSPool)
}

func (s *Service) CloseZFSPoolRecovery(ctx context.Context, actor auth.User, id, confirmation string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status, name string
		err := tx.QueryRow(ctx, `SELECT status,request->>'name' FROM jobs
			WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`, id, actor.OrganizationID, CreateZFSPool).Scan(&status, &name)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status != "recovery_required":
			return ErrZFSChangeResume
		case confirmation != name:
			return ErrInvalid
		}
		const reason = "zfs_pool_create_recovery_closed"
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status='failed',error_code=$2,finished_at=now() WHERE id=$1`, id, reason); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "failed", reason); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,'failed')`, actor.OrganizationID, actor.ID, id, CreateZFSPool+".close_recovery")
		return err
	})
}

func (s *Service) resumeZFSJob(ctx context.Context, actor auth.User, id, kind string) error {
	return s.resumeRecoverableHostJob(ctx, actor, id, kind, "", ErrZFSChangeResume)
}

func (s *Service) resumeRecoverableHostJob(ctx context.Context, actor auth.User, id, kind, resumePhase string, notAwaiting error) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, kind).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != "recovery_required" {
			return notAwaiting
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,
			started_at=CASE WHEN kind IN ($3,$4,$5,$6) THEN NULL ELSE started_at END,
			phase=COALESCE(NULLIF($2,''),phase),available_at=now() WHERE id=$1`, id, resumePhase, FilesystemSnapshot, FilesystemSnapshotRestore, RetainBackups, OperateBackupTape); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,'queued')`, actor.OrganizationID, actor.ID, id, kind+".resume")
		return err
	})
}

type zfsScrubPending struct{ status *storage.ZFSScrubStatus }

func (zfsScrubPending) Error() string { return "ZFS scrub continues on its host" }

func (s *Service) runZFSScrub(ctx context.Context, job Job) (*storage.ZFSScrubStatus, error) {
	var input agent.ZFSPoolQuery
	if err := json.Unmarshal(job.Request, &input); err != nil || !storage.ValidZFSGUID(input.PoolGUID) {
		return nil, agent.VMError{Code: "invalid_zfs_pool"}
	}
	if s.scrubZFS == nil {
		return nil, agent.VMError{Code: "zfs_scrub_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 43*time.Second)
	defer cancel()
	run, err := s.scrubZFS(work, job.OrganizationID, job.HostID, job.ID, input.PoolGUID)
	if err != nil {
		return nil, err
	}
	if !run.Valid(input.PoolGUID) {
		return nil, agent.VMError{Code: "zfs_scrub_unconfirmed"}
	}
	if run.Status != nil {
		switch run.Status.State {
		case "completed":
			if (run.Status.ScanErrors != nil && *run.Status.ScanErrors > 0) ||
				(run.Status.DataErrors != nil && *run.Status.DataErrors > 0) {
				return run.Status, agent.VMError{Code: "zfs_scrub_data_errors"}
			}
			return run.Status, nil
		case "canceled":
			return run.Status, agent.VMError{Code: "zfs_scrub_canceled"}
		}
	}
	return nil, zfsScrubPending{run.Status}
}

func (s *Service) deferZFSScrub(ctx context.Context, job Job, lease string, status *storage.ZFSScrubStatus) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		row, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',phase=$3,error_code='',attempts=0,result=$4,
			available_at=now()+interval '15 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, zfsScrubOnHost, status)
		if err != nil || row.RowsAffected() == 0 || job.Phase == zfsScrubOnHost {
			return err
		}
		return event(ctx, tx, job.ID, zfsScrubOnHost, "")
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

func (s *Service) runZFSPoolCreation(ctx context.Context, job Job) (storage.ZFSPoolCreated, error) {
	var plan storage.ZFSPoolCreatePlan
	if err := json.Unmarshal(job.Request, &plan); err != nil || !plan.Valid() {
		return storage.ZFSPoolCreated{}, agent.VMError{Code: "invalid_zfs_pool_create"}
	}
	if s.createZFSPool == nil {
		return storage.ZFSPoolCreated{}, agent.VMError{Code: "zfs_pool_create_unsupported"}
	}
	work, cancel := context.WithTimeout(ctx, 43*time.Second)
	defer cancel()
	return s.createZFSPool(work, job.OrganizationID, job.HostID, job.ID, plan)
}
