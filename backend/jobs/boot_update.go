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
	command := update.BootNodeCommand{Action: "cancel", PlanID: planID, Revision: revision, OperationID: id}
	if !agent.ValidID(hostID) || !command.Valid() {
		return Job{}, ErrInvalid
	}
	var result Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		result, err = enqueueBootUpdate(ctx, tx, actor, hostID, id, BootUpdateRequest{BootNodeCommand: command})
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
	var current update.BootNodeObservation
	err = tx.QueryRow(ctx, `SELECT boot_update FROM host_connections WHERE id=$1 AND organization_id=$2
		AND status='reachable' AND capabilities @> '{"bootUpdates":true}'::jsonb AND boot_update IS NOT NULL
		AND boot_update_seen_at>now()-interval '2 minutes'`, hostID, actor.OrganizationID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrConflict
	}
	if err != nil {
		return Job{}, err
	}
	if !current.Valid() || current.Revision != request.Revision {
		return Job{}, ErrConflict
	}
	if request.Action == "cancel" {
		if current.Update == nil || current.Update.State != "scheduled" || current.Update.PlanID != request.PlanID {
			return Job{}, ErrConflict
		}
	} else if current.Update != nil && current.Update.State == "scheduled" {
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
	work, stop := context.WithTimeout(ctx, agent.UpdateDeliveryTimeout+time.Minute)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.controlBootUpdate(work, job.OrganizationID, job.HostID, request.BootNodeCommand)
	stop()
	<-heartbeat
	return result, err
}
