package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/container-engine"
)

const (
	ChangeContainer              = "container.change"
	ContainerManagePermission    = "containers.manage"
	ContainerPrivilegePermission = "containers.privileged"
	containerOnHost              = "container_on_host"
)

var (
	ErrContainerBusy        = errors.New("the container is reserved by another operation")
	ErrContainerUnavailable = errors.New("the host does not support container jobs")
	ErrContainerPrivilege   = errors.New("the actor cannot operate privileged containers")
	ErrContainerResume      = errors.New("the container job is not awaiting recovery")
)

func (s *Service) SubmitContainer(ctx context.Context, actor auth.User, host, id, target string, request container.Request) (Job, error) {
	input := container.JobSpec{ContainerID: target, Request: request, TargetPrivileged: request.Privileged}
	if !agent.ValidID(host) || !(container.JobInput{JobSpec: input, Attempt: 1}).Valid(id) {
		return Job{}, ErrInvalid
	}
	if input.TargetPrivileged && !actor.Can(ContainerPrivilegePermission) {
		return Job{}, ErrContainerPrivilege
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var saved container.JobSpec
		err := tx.QueryRow(ctx, `SELECT request FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
			id, actor.OrganizationID, ChangeContainer).Scan(&saved)
		switch {
		case err == nil:
			if saved.ContainerID != target || saved.Request != request {
				return ErrConflict
			}
			if saved.TargetPrivileged && !actor.Can(ContainerPrivilegePermission) {
				return ErrContainerPrivilege
			}
			job, _, err = enqueue(ctx, tx, actor, host, id, ChangeContainer, saved)
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		agentID, err := containerHost(ctx, tx, actor.OrganizationID, host, request)
		if err != nil {
			return err
		}
		switch request.Action {
		case container.Create:
		case container.Clone:
			privileged, err := containerPrivilege(ctx, tx, host, request.Source)
			if err != nil {
				return err
			}
			if privileged && !actor.Can(ContainerPrivilegePermission) {
				return ErrContainerPrivilege
			}
			if privileged != request.Privileged {
				return ErrInvalid
			}
		default:
			input.TargetPrivileged, err = containerPrivilege(ctx, tx, host, target)
			if err != nil {
				return err
			}
			if input.TargetPrivileged && !actor.Can(ContainerPrivilegePermission) {
				return ErrContainerPrivilege
			}
		}
		var created bool
		job, created, err = enqueue(ctx, tx, actor, host, id, ChangeContainer, input)
		if err != nil || !created {
			return err
		}
		targets := []string{target}
		if request.Source != "" {
			targets = append(targets, request.Source)
			slices.Sort(targets)
		}
		for _, containerID := range targets {
			_, err := tx.Exec(ctx, `INSERT INTO container_job_reservations (agent_id,container_id,job_id)
				VALUES ($1,$2,$3)`, agentID, containerID, id)
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.ConstraintName == "container_job_reservations_pkey" {
				return ErrContainerBusy
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	return job, err
}

func containerHost(ctx context.Context, tx pgx.Tx, org, host string, request container.Request) (string, error) {
	var id string
	var available, hasTemplate bool
	err := tx.QueryRow(ctx, `SELECT agent_id::text,status='reachable' AND capabilities @> '{"containerManagement":true}',
		COALESCE((capabilities->'containerTemplates') ? $3::text,false)
		FROM host_connections WHERE id=$1 AND organization_id=$2`, host, org, request.Template).Scan(&id, &available, &hasTemplate)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !available {
		return "", ErrContainerUnavailable
	}
	if request.Action == container.Create && !hasTemplate {
		return "", container.ErrTemplate
	}
	return id, nil
}

func containerPrivilege(ctx context.Context, tx pgx.Tx, host, id string) (bool, error) {
	var privileged bool
	err := tx.QueryRow(ctx, `SELECT observed_state @> '{"containerPrivileged":true}'
		FROM host_resources WHERE host_id=$1 AND kind='container' AND external_id=$2
		AND present AND observation_valid AND observed_state @> '{"containerManaged":true}'`,
		host, container.InventoryPrefix+id).Scan(&privileged)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return privileged, err
}

func (s *Service) ResumeContainer(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var privileged bool
		var status string
		err := tx.QueryRow(ctx, `SELECT request @> '{"targetPrivileged":true}',status
			FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, ChangeContainer).Scan(&privileged, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if privileged && !actor.Can(ContainerPrivilegePermission) {
			return ErrContainerPrivilege
		}
		if status != "recovery_required" {
			return ErrContainerResume
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',phase='',attempts=0,
			started_at=NULL,finished_at=NULL,available_at=now(),container_attempt=container_attempt+1 WHERE id=$1`, id)
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'container.change.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

type containerPending struct{}

func (containerPending) Error() string { return "the container operation is still running on its host" }

func unconfirmedContainerHost(reason string) bool {
	switch reason {
	case "host_token", "host_not_found", "host_identity", "container_unavailable", "compute_unavailable":
		return true
	default:
		return false
	}
}

func (s *Service) runContainer(ctx context.Context, job Job) (container.Result, error) {
	var spec container.JobSpec
	if err := json.Unmarshal(job.Request, &spec); err != nil {
		return container.Result{}, err
	}
	input := container.JobInput{JobSpec: spec, Attempt: job.ContainerAttempt}
	if !input.Valid(job.ID) {
		return container.Result{}, agent.VMError{Code: "invalid_container"}
	}
	if s.containerJob == nil {
		return container.Result{}, agent.VMError{Code: "container_unavailable"}
	}
	const maxHostRun = 12*time.Hour + 2*time.Minute
	if job.StartedAt != nil && time.Since(*job.StartedAt) > maxHostRun {
		return container.Result{}, agent.VMError{Code: container.JobUnknown}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.containerJob(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return container.Result{}, err
	}
	if !status.Valid(input) {
		return container.Result{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		return container.Result{}, containerPending{}
	case "failed":
		return container.Result{}, agent.VMError{Code: status.ErrorCode}
	default:
		return *status.Result, nil
	}
}

func (s *Service) deferContainer(ctx context.Context, job Job, lease string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',phase=$3,error_code='',attempts=0,
			available_at=now()+interval '3 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, containerOnHost)
		if err != nil || result.RowsAffected() == 0 || job.Phase == containerOnHost {
			return err
		}
		return event(ctx, tx, job.ID, containerOnHost, "")
	})
}

func completeContainer(ctx context.Context, tx pgx.Tx, job Job, status string, result any) error {
	if status == "completed" {
		outcome, ok := result.(container.Result)
		if ok && outcome.State == "removed" {
			if _, err := tx.Exec(ctx, `UPDATE host_resources SET present=false,observation_valid=false
				WHERE host_id=$1 AND kind='container' AND external_id=$2`, job.HostID, container.InventoryPrefix+outcome.ID); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(ctx, "DELETE FROM container_job_reservations WHERE job_id=$1", job.ID)
	return err
}
