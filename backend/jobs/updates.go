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

type UpdateDownloadRequest struct {
	Channel    string `json:"channel"`
	ManifestID string `json:"manifestId"`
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

func (s *Service) ChangeUpdateDownload(ctx context.Context, actor auth.User, id, action string) (Job, error) {
	return s.changeUpdateJob(ctx, actor, id, action, DownloadUpdate)
}

func (s *Service) ChangeUpdateDelivery(ctx context.Context, actor auth.User, id, action string) (Job, error) {
	return s.changeUpdateJob(ctx, actor, id, action, DeliverUpdate)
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
		case action == "retry" && (job.Status == "failed" || job.Status == "recovery_required" || job.Status == "canceled"):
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
		case "invalid_update_request", "update_delivery_rejected", "update_mtls_required", "host_identity", "host_not_found":
			return failure.Code, false
		case "host_busy", "update_delivery_interrupted":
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
