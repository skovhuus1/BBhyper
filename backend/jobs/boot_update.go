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

type BootUpdateRequest struct {
	update.BootNodeCommand
	SourceJobID     string `json:"sourceJobId,omitempty"`
	RollingUpdateID string `json:"rollingUpdateId,omitempty"`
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
	if _, err := lockEvacuationHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
		return Job{}, err
	}
	job, added, err := enqueue(ctx, tx, actor, hostID, id, BootUpdate, request)
	if err != nil || !added {
		return job, err
	}
	if err := guardRollingUpdate(ctx, tx, actor.OrganizationID, hostID, request.RollingUpdateID); err != nil {
		return Job{}, err
	}
	var current update.BootNodeObservation
	var capabilities agent.Capabilities
	var kernel string
	err = tx.QueryRow(ctx, `SELECT boot_update,capabilities,kernel FROM host_connections WHERE id=$1 AND organization_id=$2
		AND status='reachable' AND capabilities @> '{"bootUpdates":true}'::jsonb AND boot_update IS NOT NULL
		AND boot_update_seen_at>now()-interval '2 minutes'`, hostID, actor.OrganizationID).Scan(&current, &capabilities, &kernel)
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
		if current.Update == nil || !current.Update.CanRestart() || current.Update.PlanID != request.PlanID || (request.Action == "reboot" && !capabilities.BootReboot) {
			return Job{}, ErrConflict
		}
	} else if current.Update != nil && (current.Update.CanRestart() || current.Update.State == "rebooting") {
		return Job{}, ErrConflict
	}
	if request.Action == "reboot" {
		baseline := bootHealthBaseline(current.Update.ScheduledBoot, kernel, capabilities)
		if _, err := tx.Exec(ctx, "UPDATE jobs SET boot_health_baseline=$2 WHERE id=$1", id, baseline); err != nil {
			return Job{}, err
		}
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
	if err := verifyRollingChild(ctx, s.db, job, request.RollingUpdateID); err != nil {
		return nil, err
	}
	if job.Attempts > 1 {
		if receipt, ok := s.observedBootResult(ctx, job, request.BootNodeCommand); ok {
			return receipt, nil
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
