package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/updatecenter"
	"virtualization-platform/update-engine"
)

const BootUpdate = "update.boot"

// Keep the panel and admission checks consistent. A stale stopped observation
// is not proof that the guest is still stopped. The host checks again locally.
const BootGuestBlockerSQL = `v.present AND v.kind IN ('vm','container') AND
 (NOT v.observation_valid OR v.observed_at IS NULL OR
  v.observed_at NOT BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
  OR COALESCE(v.observed_state->>'status','')<>'stopped')`

func checkUpdateReboot(ctx context.Context, tx pgx.Tx, org, host, operation string) error {
	if err := checkClusterReboot(ctx, tx, org, host, operation); err != nil {
		return err
	}
	var blocked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM host_resources v WHERE v.host_id=$1 AND `+BootGuestBlockerSQL+`)`, host).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return ErrConflict
	}
	return nil
}

type BootUpdateRequest struct {
	RolloutID string `json:"rolloutId,omitempty"`
	update.BootNodeCommand
	SourceJobID string `json:"sourceJobId,omitempty"`
}

func (s *Service) BootUpdates(ctx context.Context, organizationID string) ([]Job, error) {
	return s.list(ctx, organizationID, BootUpdate)
}

func (s *Service) SubmitScheduleBootUpdate(ctx context.Context, actor auth.User, sourceID, id, revision string, replaceConfig bool) (Job, error) {
	if !agent.ValidID(sourceID) || !agent.ValidID(id) || sourceID == id || !update.ValidID(revision) {
		return Job{}, ErrInvalid
	}
	var result Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var source Job
		err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
			sourceID, actor.OrganizationID, PrepareUpdate).Scan(source.destinations()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var request NodeUpdateRequest
		var prepared update.NodePreview
		if source.Status != "completed" || source.HostID == "" || json.Unmarshal(source.Request, &request) != nil || request.ExpectedPlan == "" ||
			json.Unmarshal(source.Result, &prepared) != nil || !prepared.Valid(request.ManifestID, request.Channel, request.ExpectedPlan) {
			return ErrConflict
		}
		if replaceConfig != (len(prepared.ReviewConfig) != 0) {
			return ErrInvalid
		}
		command := update.BootNodeCommand{Action: "schedule", PlanID: prepared.PlanID, Revision: revision,
			OperationID: id, Channel: prepared.Channel, ReplaceConfig: replaceConfig}
		result, err = enqueueBootUpdate(ctx, tx, actor, source.HostID, id, BootUpdateRequest{BootNodeCommand: command, SourceJobID: sourceID})
		return err
	})
	return result, err
}

func (s *Service) SubmitCancelBootUpdate(ctx context.Context, actor auth.User, hostID, id, planID, revision string) (Job, error) {
	return s.changeHostBootUpdate(ctx, actor, hostID, update.BootNodeCommand{Action: "cancel", PlanID: planID, Revision: revision, OperationID: id})
}

func (s *Service) SubmitRebootForUpdate(ctx context.Context, actor auth.User, hostID, id, planID, revision string) (Job, error) {
	return s.changeHostBootUpdate(ctx, actor, hostID, update.BootNodeCommand{Action: "reboot", PlanID: planID, Revision: revision, OperationID: id})
}

func (s *Service) changeHostBootUpdate(ctx context.Context, actor auth.User, hostID string, command update.BootNodeCommand) (Job, error) {
	if !agent.ValidID(hostID) || !command.Valid() {
		return Job{}, ErrInvalid
	}
	var result Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		result, err = enqueueBootUpdate(ctx, tx, actor, hostID, command.OperationID, BootUpdateRequest{BootNodeCommand: command})
		return err
	})
	return result, err
}

func enqueueBootUpdate(ctx context.Context, tx pgx.Tx, actor auth.User, hostID, id string, request BootUpdateRequest) (Job, error) {
	if err := requireHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
		return Job{}, err
	}
	job, added, err := enqueue(ctx, tx, actor, hostID, id, BootUpdate, request)
	if err != nil || !added {
		return job, err
	}
	if request.RolloutID == "" {
		// Different tabs may submit the same intent with different job IDs.
		if _, err := tx.Exec(ctx, "SELECT id FROM host_connections WHERE id=$1 FOR NO KEY UPDATE", hostID); err != nil {
			return Job{}, err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs WHERE host_id=$1 AND id<>$2
			AND kind IN ('update.boot','host.restart') AND status IN ('queued','running','retrying'))`, hostID, id).Scan(&pending); err != nil {
			return Job{}, err
		}
		if pending {
			return Job{}, ErrConflict
		}
	}
	if request.Action == "reboot" {
		if err := checkUpdateReboot(ctx, tx, actor.OrganizationID, hostID, id); err != nil {
			return Job{}, err
		}
	}
	var current update.BootNodeObservation
	var canReboot bool
	err = tx.QueryRow(ctx, `SELECT boot_update,capabilities @> '{"bootReboot":true}'::jsonb FROM host_connections WHERE id=$1 AND organization_id=$2
		AND status='reachable' AND capabilities @> '{"bootUpdates":true}'::jsonb AND boot_update IS NOT NULL
		AND boot_update_seen_at>now()-interval '2 minutes'`, hostID, actor.OrganizationID).Scan(&current, &canReboot)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrConflict
	}
	if err != nil {
		return Job{}, err
	}
	if !current.Valid() || current.Revision != request.Revision {
		return Job{}, ErrConflict
	}
	if request.Action == "cancel" || request.Action == "reboot" {
		if current.Update == nil || !current.Update.CanRestart() || current.Update.PlanID != request.PlanID || (request.Action == "reboot" && !canReboot) {
			return Job{}, ErrConflict
		}
	} else if current.Update != nil && (current.Update.CanRestart() || current.Update.State == "rebooting") {
		return Job{}, ErrConflict
	}
	return job, nil
}

func (s *Service) ChangeBootUpdateJob(ctx context.Context, actor auth.User, id, action string) (Job, error) {
	return s.changeUpdateJob(ctx, actor, id, action, BootUpdate)
}

func (s *Service) runBootUpdate(ctx context.Context, job Job, lease string) (any, error) {
	if s.controlBootUpdate == nil {
		return nil, updatecenter.ErrUnavailable
	}
	var request BootUpdateRequest
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || request.OperationID != job.ID {
		return nil, ErrInvalid
	}
	if job.Attempts > 1 {
		if receipt, ok := s.observedBootResult(ctx, job, request.BootNodeCommand); ok {
			return receipt, nil
		}
	}
	if request.Action == "reboot" {
		err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			if request.RolloutID != "" {
				var active bool
				err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cluster_rollouts c JOIN host_connections h ON h.cluster_id=c.cluster_id AND h.organization_id=c.organization_id
 JOIN users u ON u.id=c.actor_id AND u.organization_id=c.organization_id AND u.disabled_at IS NULL
 JOIN role_assignments a ON a.user_id=u.id AND a.scope_kind='organization' AND a.scope_id=c.organization_id
 JOIN role_permissions p ON p.role_id=a.role_id AND p.permission_id='updates.manage'
 WHERE c.id=$1 AND c.organization_id=$2 AND h.id=$3 AND c.state='running' AND (c.steps->c.position_index)->>'operationId'=$4)`, request.RolloutID, job.OrganizationID, job.HostID, job.ID).Scan(&active)
				if err != nil {
					return err
				}
				healthy, err := rolloutGuestsHealthy(ctx, tx, request.RolloutID)
				if err != nil {
					return err
				}
				if !active || !healthy {
					return ErrConflict
				}
			}
			return checkUpdateReboot(ctx, tx, job.OrganizationID, job.HostID, job.ID)
		})
		if errors.Is(err, ErrConflict) {
			return nil, agent.VMError{Code: "update_boot_changed"}
		}
		if err != nil {
			return nil, err
		}
	}
	work, stop := context.WithTimeout(ctx, agent.UpdateDeliveryTimeout+time.Minute)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.controlBootUpdate(work, job.OrganizationID, job.HostID, request.BootNodeCommand)
	stop()
	<-heartbeat
	if err != nil {
		if _, retry := updateDeliveryFailure(err); retry {
			if receipt, ok := s.observedBootResult(ctx, job, request.BootNodeCommand); ok {
				return receipt, nil
			}
		}
		return nil, err
	}
	return result, nil
}

func (s *Service) observedBootResult(ctx context.Context, job Job, command update.BootNodeCommand) (update.BootNodeUpdate, bool) {
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var observation update.BootNodeObservation
	if err := s.db.QueryRow(read, `SELECT boot_update FROM host_connections
		WHERE id=$1 AND organization_id=$2 AND boot_update IS NOT NULL`, job.HostID, job.OrganizationID).Scan(&observation); err != nil ||
		!observation.Valid() || observation.Update == nil || !command.MatchesResult(*observation.Update) {
		return update.BootNodeUpdate{}, false
	}
	return *observation.Update, true
}

// ReconcileObservedBootUpdate completes a job whose response was lost when the
// authenticated inventory refresh later reports the result for that operation.
func ReconcileObservedBootUpdate(ctx context.Context, tx pgx.Tx, hostID string, observation update.BootNodeObservation) error {
	receipt := observation.Update
	if receipt == nil || receipt.OperationID == "" || receipt.State == "not_scheduled" || !observation.Valid() {
		return nil
	}
	// A fresh inventory, an empty reservation or a different plan cannot
	// acknowledge this reboot. Keep the original job result for auditing.
	// A confirmed failure ends the reservation, but the peer health check
	// continues to block the rollout until that host has recovered.
	if receipt.State == "installed" || receipt.State == "reboot_failed" || receipt.State == "failed" {
		_, err := tx.Exec(ctx, `UPDATE jobs SET cluster_reboot_pending=false
 WHERE id=$1 AND host_id=$2 AND kind=$3 AND cluster_reboot_pending AND status='completed'
 AND request->>'action'='reboot' AND request->>'planId'=$4
 AND result->>'scheduledBoot'=$5 AND result->>'version'=$6
 AND result->>'operationId'=id::text`, receipt.OperationID, hostID, BootUpdate, receipt.PlanID, receipt.ScheduledBoot, receipt.Version)
		if err != nil {
			return err
		}
	}
	var data json.RawMessage
	err := tx.QueryRow(ctx, `SELECT request FROM jobs WHERE id=$1 AND host_id=$2 AND kind=$3
		AND status IN ('retrying','recovery_required') FOR UPDATE SKIP LOCKED`, receipt.OperationID, hostID, BootUpdate).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var request BootUpdateRequest
	if json.Unmarshal(data, &request) != nil || !request.Valid() || !request.MatchesResult(*receipt) {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE jobs SET status='completed',error_code='',result=$2,finished_at=now()
		WHERE id=$1`, receipt.OperationID, receipt); err != nil {
		return err
	}
	return event(ctx, tx, receipt.OperationID, "completed", "")
}
