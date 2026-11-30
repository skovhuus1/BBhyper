package jobs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

const maxAttempts = 3

func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, lease, err := s.claim(ctx)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			if ctx.Err() == nil {
				log.Error("claim VM creation job", "error", err.Error())
			}
		default:
			if err := s.execute(ctx, job, lease); err != nil && ctx.Err() == nil {
				log.Error("record VM creation job", "job", job.ID, "error", err.Error())
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) claim(ctx context.Context) (Job, string, error) {
	var job Job
	var lease string
	var empty bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `WITH expired AS (
			UPDATE jobs SET status='recovery_required',error_code='vm_result_unknown',
				finished_at=now(),lease_token=NULL,lease_until=NULL
			WHERE kind='vm.create' AND status='running' AND lease_until<=now() AND attempts>=$1
			RETURNING id
		)
		INSERT INTO job_events (job_id,status,detail)
		SELECT id,'recovery_required','vm_result_unknown' FROM expired`, maxAttempts)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `WITH candidate AS (
			SELECT id AS candidate_id FROM jobs
			WHERE kind='vm.create' AND attempts<$1 AND (
				(status IN ('queued','retrying') AND available_at<=now()) OR
				(status='running' AND lease_until<=now()))
			ORDER BY available_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		UPDATE jobs SET status='running',attempts=attempts+1,started_at=COALESCE(started_at,now()),
			lease_token=gen_random_uuid(),lease_until=now()+interval '60 seconds'
		FROM candidate WHERE jobs.id=candidate.candidate_id RETURNING `+columns+`,lease_token::text`,
			maxAttempts).Scan(append(job.destinations(), &lease)...)
		if errors.Is(err, pgx.ErrNoRows) {
			empty = true
			return nil
		}
		if err != nil {
			return err
		}
		return event(ctx, tx, job.ID, "running", "")
	})
	if err == nil && empty {
		return Job{}, "", pgx.ErrNoRows
	}
	return job, lease, err
}

func (s *Service) execute(ctx context.Context, job Job, lease string) error {
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	result, err := s.createVM(work, job.OrganizationID, job.HostID, job.ID, job.Request)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && job.Request.Start && result.State != "running" && result.State != "suspended" {
		err = agent.VMError{Code: "vm_result_unknown"}
	}
	status, reason := "completed", ""
	var output *agent.VMResult
	if err == nil {
		output = &result
	} else {
		var retry bool
		reason, retry = failure(err)
		status = "failed"
		if retry && job.Attempts < maxAttempts {
			status = "retrying"
		} else if retry {
			status = "recovery_required"
		}
	}
	record, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(record, `UPDATE jobs SET status=$3,error_code=$4,result=$5,
			available_at=now()+make_interval(secs => attempts*3),
			finished_at=CASE WHEN $3='retrying' THEN NULL ELSE now() END,lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, status, reason, output)
		if err != nil || change.RowsAffected() == 0 {
			return err
		}
		return event(record, tx, job.ID, status, reason)
	})
}

func failure(err error) (code string, retry bool) {
	var input agent.VMError
	if errors.As(err, &input) {
		switch input.Code {
		case "invalid_vm", "host_not_found", "host_identity", "compute_unavailable",
			"vm_capacity", "vm_iso_missing", "kvm_unavailable", "vm_definition_conflict", "vm_start_failed":
			return input.Code, false
		case "host_busy", "vm_result_unknown":
			return input.Code, true
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) {
		switch response.Status {
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return "compute_unavailable", false
		case http.StatusUnauthorized, http.StatusForbidden:
			return "host_token", false
		}
	}
	return "host_unavailable", true
}
