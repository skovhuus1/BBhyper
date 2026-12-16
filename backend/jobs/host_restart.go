package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/update-engine"
)

const RestartHost = "host.restart"
const hostRestartWaiting = "host_restart_waiting"

func (s *Service) SubmitHostRestart(ctx context.Context, actor auth.User, hostID string, request update.HostRestartCommand) (Job, error) {
	if !agent.ValidID(hostID) || !request.Valid() {
		return Job{}, ErrInvalid
	}
	var result Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var currentBoot string
		var reachable, scheduledUpdate bool
		err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities->>'hostRestartBootId',''),
			status='reachable' AND COALESCE(last_contact>now()-interval '2 minutes',false),
			COALESCE(boot_update #>> '{update,state}' IN ('scheduled','rebooting','reboot_failed','recovery_required'),false)
			FROM host_connections WHERE id=$1 AND organization_id=$2 FOR UPDATE`, hostID, actor.OrganizationID).
			Scan(&currentBoot, &reachable, &scheduledUpdate)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if existing, err := replayHostRestart(ctx, tx, actor, hostID, request); err != nil || existing != nil {
			if existing != nil {
				result = *existing
			}
			return err
		}
		if !reachable || currentBoot != request.BootID {
			return agent.VMError{Code: "host_restart_changed"}
		}
		if scheduledUpdate {
			return agent.VMError{Code: "host_restart_update_pending"}
		}
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE host_id=$1
			AND kind IN ('host.restart','update.boot') AND status IN ('queued','running','retrying'))`, hostID).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return agent.VMError{Code: "host_restart_pending"}
		}
		if err := checkClusterReboot(ctx, tx, actor.OrganizationID, hostID, request.OperationID); err != nil {
			if errors.Is(err, ErrConflict) {
				return agent.VMError{Code: "host_restart_pending"}
			}
			return err
		}
		result, _, err = enqueue(ctx, tx, actor, hostID, request.OperationID, RestartHost, request)
		return err
	})
	return result, err
}

func replayHostRestart(ctx context.Context, tx pgx.Tx, actor auth.User, hostID string, request update.HostRestartCommand) (*Job, error) {
	var existing bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1)", request.OperationID).Scan(&existing); err != nil || !existing {
		return nil, err
	}
	job, _, err := enqueue(ctx, tx, actor, hostID, request.OperationID, RestartHost, request)
	return &job, err
}

func (s *Service) runHostRestart(ctx context.Context, job Job, lease string) (any, error) {
	var request update.HostRestartCommand
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || request.OperationID != job.ID {
		return nil, ErrInvalid
	}
	if s.controlHostRestart == nil {
		return nil, agent.VMError{Code: "host_restart_unavailable"}
	}
	if time.Since(job.CreatedAt) >= 5*time.Minute {
		return nil, agent.VMError{Code: "host_restart_unconfirmed"}
	}
	// A peer may have failed or a guest started after admission. Keep the
	// reservation while blocked: a prior attempt may already have reached the
	// agent, so inventory can still reconcile its receipt.
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := checkClusterReboot(ctx, tx, job.OrganizationID, job.HostID, job.ID); err != nil {
			return err
		}
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND host_id=$2 AND organization_id=$3
 AND kind='host.restart' AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp())`,
			job.ID, job.HostID, job.OrganizationID, lease).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return nil, hostJobPending{phase: hostRestartWaiting}
		}
		return nil, agent.VMError{Code: "host_restart_unconfirmed"}
	}
	work, stop := context.WithTimeout(ctx, agent.HostRestartTimeout+10*time.Second)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	receipt, err := s.controlHostRestart(work, job.OrganizationID, job.HostID, request)
	stop()
	<-heartbeat
	if err != nil {
		if _, retry := hostRestartFailure(err); retry {
			return nil, hostJobPending{phase: hostRestartWaiting}
		}
		return nil, err
	}
	if !receipt.Valid() || receipt.HostRestartCommand != request {
		return nil, agent.ErrProtocol
	}
	switch receipt.State {
	case "completed":
		return receipt, nil
	case "failed":
		return receipt, agent.VMError{Code: receipt.Code}
	default:
		return nil, hostJobPending{phase: hostRestartWaiting}
	}
}

func hostRestartFailure(err error) (string, bool) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "host_busy":
			return failure.Code, true
		case "host_unavailable", "host_restart_unconfirmed":
			return "host_restart_unconfirmed", true
		case "host_restart_changed", "host_restart_pending", "host_restart_update_pending", "host_restart_workloads_active", "host_restart_backup_active",
			"host_restart_failed", "host_restart_mtls_required", "host_restart_unavailable", "host_identity", "host_not_found":
			return failure.Code, false
		}
	}
	var connection net.Error
	var response *agent.HTTPError
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.As(err, &connection) ||
		(errors.As(err, &response) && response.Status >= http.StatusInternalServerError) {
		return "host_restart_unconfirmed", true
	}
	return "host_restart_failed", false
}

// ReconcileObservedHostRestart records an authenticated final receipt even if the
// management process went down with the restarted host or lost the agent response.
// Settling a running job clears its lease so an earlier worker response cannot overwrite it.
func ReconcileObservedHostRestart(ctx context.Context, tx pgx.Tx, hostID string, receipt update.HostRestartReceipt) error {
	if !receipt.Valid() || (receipt.State != "completed" && receipt.State != "failed") {
		return nil
	}
	var request json.RawMessage
	err := tx.QueryRow(ctx, `SELECT request FROM jobs WHERE id=$1 AND host_id=$2 AND kind=$3
		AND status IN ('queued','running','retrying','recovery_required') FOR UPDATE SKIP LOCKED`,
		receipt.OperationID, hostID, RestartHost).Scan(&request)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var original update.HostRestartCommand
	if json.Unmarshal(request, &original) != nil || original != receipt.HostRestartCommand {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE jobs SET status=$2,error_code=$3,result=$4,finished_at=now(),
		lease_token=NULL,lease_until=NULL WHERE id=$1`,
		receipt.OperationID, receipt.State, receipt.Code, receipt); err != nil {
		return err
	}
	return event(ctx, tx, receipt.OperationID, receipt.State, receipt.Code)
}
