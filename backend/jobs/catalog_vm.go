package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/media"
)

type CatalogVMRequest struct {
	agent.VMRequest
	Installation ISOPublicRequest `json:"installation"`
}

func (s *Service) SubmitVMWithMedia(ctx context.Context, actor auth.User, host, id string, vm agent.VMRequest, iso ISOInput) (Job, error) {
	vm.Name = strings.TrimSpace(vm.Name)
	if !agent.ValidID(host) || vm.ISO != "" || vm.ISOSHA256 != "" || vm.ISOTemporary || vm.ISOCacheID != "" ||
		vm.UbuntuProfile != nil || vm.Definition(id).Validate() != nil || iso.Catalog == nil || !media.ValidChecksum(iso.SHA256) {
		return Job{}, ErrInvalid
	}
	request, err := iso.Normalize()
	if err != nil {
		return Job{}, err
	}
	iso.Request = request
	public, err := publicISORequest(iso)
	if err != nil {
		return Job{}, err
	}
	var job Job
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := lockMediaSubmissions(ctx, tx, host); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, CreateVMWithMedia, CatalogVMRequest{
			VMRequest: vm, Installation: public,
		})
		if err != nil {
			return err
		}
		return s.saveSource(ctx, tx, job.ID, iso.URL, created)
	})
	return job, err
}

func (s *Service) createVMWithMedia(ctx context.Context, job Job, lease string) (agent.VMResult, error) {
	var request CatalogVMRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return agent.VMResult{}, err
	}
	verified := job.InstallationMedia
	if verified == nil {
		if err := s.setInstallationPhase(ctx, job.ID, lease, "downloading", nil); err != nil {
			return agent.VMResult{}, err
		}
		result, err := s.transferISO(ctx, job, lease, request.Installation)
		if err != nil {
			return agent.VMResult{}, err
		}
		verified = &result
	}
	if !verified.Verified || verified.Name != request.Installation.Name || verified.SHA256 != request.Installation.SHA256 ||
		(verified.Policy != media.Permanent && verified.Policy != media.Temporary) ||
		(!request.Installation.Temporary && verified.Policy != media.Permanent) ||
		(verified.CacheID != "" && (verified.Policy != media.Temporary || !agent.ValidID(verified.CacheID))) {
		return agent.VMResult{}, agent.ErrProtocol
	}
	if err := s.setInstallationPhase(ctx, job.ID, lease, "creating", verified); err != nil {
		return agent.VMResult{}, err
	}
	vm := request.VMRequest
	vm.ISO, vm.ISOSHA256, vm.ISOTemporary = verified.Name, verified.SHA256, verified.Policy == media.Temporary
	vm.ISOCacheID = verified.CacheID
	return s.provisionVM(ctx, job, vm)
}

func (s *Service) setInstallationPhase(ctx context.Context, id, lease, phase string, verified *media.Result) error {
	record, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var payload any
	if verified != nil {
		payload = *verified
	}
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(record, `UPDATE jobs SET phase=$3,lease_until=now()+interval '60 seconds',
			installation_media=COALESCE($4::jsonb,installation_media)
			WHERE id=$1 AND lease_token=$2 AND status='running'`, id, lease, phase, payload)
		if err != nil {
			return err
		}
		if change.RowsAffected() != 1 {
			return ErrConflict
		}
		return event(record, tx, id, phase, "")
	})
}
