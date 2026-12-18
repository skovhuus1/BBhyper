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

const DownloadUpdate = "update.download"
const DeliverUpdate = "update.deliver"
const PlanUpdate = "update.plan"
const PrepareUpdate = "update.prepare"

// UpdateJob follows a single operation beyond the bounded update history.
// Users with updates.manage need no access to unrelated task kinds.
func (s *Service) UpdateJob(ctx context.Context, org, id string) (Job, error) {
	if !agent.ValidID(id) {
		return Job{}, ErrNotFound
	}
	var job Job
	err := s.db.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND id=$2 AND kind=ANY($3::text[])`, org, id,
		[]string{DownloadUpdate, DeliverUpdate, PlanUpdate, PrepareUpdate, BootUpdate}).Scan(job.destinations()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return job, err
}

type UpdateDownloadRequest struct {
	Channel    string `json:"channel"`
	ManifestID string `json:"manifestId"`
}

type NodeUpdateRequest struct {
	UpdateDownloadRequest
	SourceJobID  string `json:"sourceJobId"`
	ExpectedPlan string `json:"expectedPlan,omitempty"`
}

func (s *Service) SubmitUpdateDownload(ctx context.Context, actor auth.User, id string, request UpdateDownloadRequest) (Job, error) {
	if !agent.ValidID(id) || !update.ValidChannel(request.Channel) || !update.ValidID(request.ManifestID) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		job, _, err = enqueue(ctx, tx, actor, "", id, DownloadUpdate, request)
		return err
	})
	return job, err
}

func (s *Service) UpdateDownloads(ctx context.Context, organizationID string) ([]Job, error) {
	return s.list(ctx, organizationID, DownloadUpdate)
}

func (s *Service) SubmitUpdateDelivery(ctx context.Context, actor auth.User, hostID, id string, request UpdateDownloadRequest) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !update.ValidChannel(request.Channel) || !update.ValidID(request.ManifestID) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
			return err
		}
		var err error
		job, _, err = enqueue(ctx, tx, actor, hostID, id, DeliverUpdate, request)
		return err
	})
	return job, err
}

func (s *Service) UpdateDeliveries(ctx context.Context, organizationID string) ([]Job, error) {
	return s.list(ctx, organizationID, DeliverUpdate)
}

func (s *Service) UpdatePlans(ctx context.Context, organizationID string) ([]Job, error) {
	return s.list(ctx, organizationID, PlanUpdate, PrepareUpdate)
}

func (s *Service) SubmitUpdatePlan(ctx context.Context, actor auth.User, sourceID, id string, prepare bool) (Job, error) {
	if !agent.ValidID(sourceID) || !agent.ValidID(id) || id == sourceID {
		return Job{}, ErrInvalid
	}
	prior, kind := DeliverUpdate, PlanUpdate
	if prepare {
		prior, kind = PlanUpdate, PrepareUpdate
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var source Job
		err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
			sourceID, actor.OrganizationID, prior).Scan(source.destinations()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if source.Status != "completed" || source.HostID == "" {
			return ErrConflict
		}
		if err := requireHost(ctx, tx, actor.OrganizationID, source.HostID); err != nil {
			return err
		}
		var request NodeUpdateRequest
		if err := json.Unmarshal(source.Request, &request.UpdateDownloadRequest); err != nil {
			return err
		}
		if !update.ValidID(request.ManifestID) || !update.ValidChannel(request.Channel) {
			return ErrInvalid
		}
		request.SourceJobID = sourceID
		if prepare {
			var preview update.NodePreview
			if json.Unmarshal(source.Result, &preview) != nil || !preview.Valid(request.ManifestID, request.Channel, "") {
				return ErrConflict
			}
			request.ExpectedPlan = preview.PlanID
		} else {
			var receipt update.StagedUpdate
			if json.Unmarshal(source.Result, &receipt) != nil || receipt.ID != request.ManifestID || receipt.Manifest.Channel != request.Channel {
				return ErrConflict
			}
		}
		job, _, err = enqueue(ctx, tx, actor, source.HostID, id, kind, request)
		return err
	})
	return job, err
}

func (s *Service) ChangeUpdateDownload(ctx context.Context, actor auth.User, id, action string) (Job, error) {
	return s.changeUpdateJob(ctx, actor, id, action, DownloadUpdate)
}

func (s *Service) ChangeUpdateDelivery(ctx context.Context, actor auth.User, id, action string) (Job, error) {
	return s.changeUpdateJob(ctx, actor, id, action, DeliverUpdate)
}

func (s *Service) ChangeUpdatePlan(ctx context.Context, actor auth.User, id, action string, prepare bool) (Job, error) {
	kind := PlanUpdate
	if prepare {
		kind = PrepareUpdate
	}
	return s.changeUpdateJob(ctx, actor, id, action, kind)
}

func (s *Service) changeUpdateJob(ctx context.Context, actor auth.User, id, action, kind string) (Job, error) {
	if !agent.ValidID(id) {
		return Job{}, ErrNotFound
	}
	if action != "cancel" && action != "retry" {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, kind).Scan(job.destinations()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var state string
		switch {
		case action == "cancel" && job.Status == "canceled":
			return nil
		case action == "cancel" && (job.Status == "queued" || job.Status == "retrying"):
			state = "canceled"
			err = tx.QueryRow(ctx, `UPDATE jobs SET status=$2,finished_at=now(),error_code='' WHERE id=$1
				RETURNING `+columns, id, state).Scan(job.destinations()...)
		case action == "retry" && job.ErrorCode != "update_boot_workloads_active" && job.ErrorCode != "update_boot_backup_active" && (job.Status == "failed" || job.Status == "recovery_required" || job.Status == "canceled"):
			if kind == BootUpdate {
				var command BootUpdateRequest
				if json.Unmarshal(job.Request, &command) != nil {
					return ErrInvalid
				}
				if command.Action == "reboot" {
					if err := checkClusterReboot(ctx, tx, actor.OrganizationID, job.HostID, id); err != nil {
						return err
					}
				}
			}
			state = "queued"
			err = tx.QueryRow(ctx, `UPDATE jobs SET status=$2,error_code='',attempts=0,available_at=now(),
				started_at=NULL,finished_at=NULL,result=NULL WHERE id=$1 RETURNING `+columns, id, state).Scan(job.destinations()...)
		default:
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, state, action); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,$5)`, actor.OrganizationID, actor.ID, id, kind+"."+action, state)
		return err
	})
	return job, err
}

func (s *Service) runUpdateDownload(ctx context.Context, job Job, lease string) (any, error) {
	if s.downloadUpdate == nil {
		return nil, updatecenter.ErrUnavailable
	}
	var request UpdateDownloadRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return nil, err
	}
	work, stop := context.WithTimeout(ctx, 15*time.Minute)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.downloadUpdate(work, request.Channel, request.ManifestID)
	stop()
	<-heartbeat
	return result, err
}

func (s *Service) runUpdateDelivery(ctx context.Context, job Job, lease string) (any, error) {
	if s.deliverUpdate == nil {
		return nil, updatecenter.ErrUnavailable
	}
	var request UpdateDownloadRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return nil, err
	}
	work, stop := context.WithTimeout(ctx, agent.UpdateDeliveryTimeout+2*time.Minute)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.deliverUpdate(work, job.OrganizationID, job.HostID, request.Channel, request.ManifestID)
	stop()
	<-heartbeat
	return result, err
}

func (s *Service) runUpdatePlan(ctx context.Context, job Job, lease string) (any, error) {
	if s.planUpdate == nil {
		return nil, updatecenter.ErrUnavailable
	}
	var request NodeUpdateRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return nil, err
	}
	if (job.Kind == PrepareUpdate) != (request.ExpectedPlan != "") {
		return nil, ErrInvalid
	}
	work, stop := context.WithTimeout(ctx, agent.UpdateDeliveryTimeout+time.Minute)
	defer stop()
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	result, err := s.planUpdate(work, job.OrganizationID, job.HostID, request.ManifestID,
		agent.UpdatePlanRequest{Channel: request.Channel, ExpectedPlan: request.ExpectedPlan})
	stop()
	<-heartbeat
	if err != nil {
		return nil, err
	}
	return result, nil
}

func updateDeliveryFailure(err error) (string, bool) {
	switch {
	case errors.Is(err, update.ErrDeliveryMissing):
		return "update_cache_missing", false
	case errors.Is(err, update.ErrDeliverySource):
		return "update_cache_invalid", false
	case errors.Is(err, updatecenter.ErrUnavailable):
		return "updates_unavailable", false
	}
	var failure agent.VMError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "invalid_update_request", "update_delivery_rejected", "update_mtls_required", "host_identity", "host_not_found",
			"update_plan_changed", "update_plan_rejected", "update_node_cache_missing", "update_boot_changed", "update_boot_rejected", "update_boot_workloads_active", "update_boot_backup_active":
			return failure.Code, false
		case "host_busy", "update_delivery_interrupted", "update_plan_interrupted", "update_boot_interrupted":
			return failure.Code, true
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) {
		switch response.Status {
		case 404, 405:
			return "update_agent_unavailable", false
		case 401, 403:
			return "host_token", false
		}
	}
	return "update_delivery_interrupted", true
}

func updateFailure(err error) (string, bool) {
	switch {
	case errors.Is(err, update.ErrReleaseChanged):
		return "update_release_changed", false
	case errors.Is(err, updatecenter.ErrUnavailable):
		return "updates_unavailable", false
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "update_download_interrupted", true
	default:
		return "update_download_failed", false
	}
}
