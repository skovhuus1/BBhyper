package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const FilesystemSnapshot = "vm.filesystem.snapshot"
const filesystemSnapshotOnHost = "filesystem_snapshot_on_host"
const filesystemSnapshotUnconfirmed = "snapshot_unconfirmed"

func (s *Service) RunFilesystemSnapshotPlans(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		started, err := s.startFilesystemSnapshotPlan(work)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("process filesystem snapshot plans", "error", err.Error())
		}
		if started && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) startFilesystemSnapshotPlan(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var input compute.FilesystemSnapshotRequest
		var actor auth.User
		var host, expression string
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT p.id::text,p.host_id::text,p.vm_id::text,p.cron,p.keep_count,
			p.actor_id::text,p.organization_id::text,now()
			FROM filesystem_snapshot_plans p
			LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id
			WHERE p.enabled AND p.next_run_at<=now() AND p.available_at<=now()
			AND COALESCE(j.status,'') NOT IN ('queued','running','retrying','recovery_required')
			ORDER BY p.next_run_at,p.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`).
			Scan(&input.PlanID, &host, &input.VMID, &expression, &input.Keep, &actor.ID, &actor.OrganizationID, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, CreateBackupPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return pauseFilesystemSnapshotPlan(ctx, tx, input.PlanID, "authorization_revoked")
		}
		schedule, err := parseBackupCron(expression)
		if err != nil {
			return pauseFilesystemSnapshotPlan(ctx, tx, input.PlanID, "invalid_snapshot_plan")
		}
		next := schedule.Next(now.UTC())
		if next.IsZero() {
			return pauseFilesystemSnapshotPlan(ctx, tx, input.PlanID, "invalid_snapshot_plan")
		}
		jobID, outcome, err := queueFilesystemSnapshot(ctx, tx, actor, host, compute.NewID(), input)
		if err != nil {
			return err
		}
		switch outcome {
		case "host_unavailable", "vm_power_busy", "snapshot_vm_waiting":
			_, err := tx.Exec(ctx, `UPDATE filesystem_snapshot_plans SET available_at=now()+interval '1 minute',last_outcome=$2
				WHERE id=$1`, input.PlanID, outcome)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE filesystem_snapshot_plans SET next_run_at=$2,available_at=now(),last_outcome=$3,
			last_job_id=COALESCE(NULLIF($4,'')::uuid,last_job_id) WHERE id=$1`, input.PlanID, next, outcome, jobID)
		return err
	})
	return processed, err
}

func pauseFilesystemSnapshotPlan(ctx context.Context, tx pgx.Tx, id, reason string) error {
	_, err := tx.Exec(ctx, `UPDATE filesystem_snapshot_plans SET enabled=false,revision=gen_random_uuid(),last_outcome=$2
		WHERE id=$1`, id, reason)
	return err
}

func queueFilesystemSnapshot(ctx context.Context, tx pgx.Tx, actor auth.User, host, id string, input compute.FilesystemSnapshotRequest) (string, string, error) {
	var available, observed, guestAgent, localDisk, running bool
	err := tx.QueryRow(ctx, `SELECT h.status='reachable' AND h.capabilities @> '{"vmFilesystemSnapshots":true}',r.observation_valid,
		COALESCE(r.observed_state @> '{"guestAgentEnabled":true}',false),
		COALESCE(r.observed_state->>'systemDiskZfsPoolGuid','')='' AND
			COALESCE(r.observed_state->'dataDisks','[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb),
		COALESCE(r.observed_state->>'status'='running' AND NOT (r.observed_state @> '{"paused":true}'),false),
		COALESCE(r.observed_state->>'configurationRevision','')
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.id=$1 AND h.organization_id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present FOR UPDATE OF r`,
		host, actor.OrganizationID, input.VMID).Scan(&available, &observed, &guestAgent, &localDisk, &running, &input.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "snapshot_vm_not_found", nil
	}
	if err != nil {
		return "", "", err
	}
	if !available || !observed || !input.Valid() {
		return "", "host_unavailable", nil
	}
	if !guestAgent || !localDisk {
		return "", "snapshot_guest_unavailable", nil
	}
	if !running {
		return "", "snapshot_vm_waiting", nil
	}
	err = pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
		_, err := enqueueVMChange(ctx, savepoint, actor, host, id, input.VMID, FilesystemSnapshot, input)
		return err
	})
	if errors.Is(err, ErrPowerBusy) {
		return "", "vm_power_busy", nil
	}
	return id, "queued", err
}

func (s *Service) runFilesystemSnapshot(ctx context.Context, job Job) (*compute.FilesystemSnapshotReceipt, error) {
	var input compute.FilesystemSnapshotRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_snapshot_rotation"}
	}
	if s.filesystemSnapshot == nil {
		return nil, agent.VMError{Code: "snapshot_guest_unavailable"}
	}
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, CreateBackupPermission)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, agent.VMError{Code: "snapshot_authorization_revoked"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.filesystemSnapshot(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 2*time.Minute {
			return nil, agent.VMError{Code: filesystemSnapshotUnconfirmed}
		}
		return nil, hostJobPending{filesystemSnapshotOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}

func (s *Service) ResumeFilesystemSnapshot(ctx context.Context, actor auth.User, id string) error {
	err := s.resumeRecoverableHostJob(ctx, actor, id, FilesystemSnapshot, filesystemSnapshotOnHost, ErrConflict)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "jobs_active_vm_change" {
		return ErrPowerBusy
	}
	return err
}
