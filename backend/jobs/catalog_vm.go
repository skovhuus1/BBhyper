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
	"virtualization-platform/compute-engine"
)

type CatalogVMRequest struct {
	agent.VMRequest
	Installation ISOPublicRequest     `json:"installation"`
	Autoinstall  bool                 `json:"autoinstall,omitempty"`
	Peer         *agent.PeerISOSource `json:"peer,omitempty"`
}

func (s *Service) SubmitVMWithMedia(ctx context.Context, actor auth.User, host, id string, vm agent.VMRequest, iso ISOInput) (Job, error) {
	return s.submitVMWithMedia(ctx, actor, host, id, vm, iso, nil)
}

func (s *Service) SubmitUbuntuVM(ctx context.Context, actor auth.User, host, id string, vm agent.VMRequest, iso ISOInput, options UbuntuOptions) (Job, error) {
	if !agent.ValidID(id) || iso.Catalog == nil || iso.Catalog.Product != "Ubuntu Server" || !vm.Start {
		return Job{}, ErrUbuntuProfile
	}
	profile, err := s.ubuntuProfile(ctx, id, options)
	if err != nil {
		return Job{}, err
	}
	return s.submitVMWithMedia(ctx, actor, host, id, vm, iso, &profile)
}

func (s *Service) submitVMWithMedia(ctx context.Context, actor auth.User, host, id string, vm agent.VMRequest, iso ISOInput, profile *compute.UbuntuProfile) (Job, error) {
	vm.Name = strings.TrimSpace(vm.Name)
	if !agent.ValidID(host) || vm.ISO != "" || vm.ExternalISO != (compute.ExternalISO{}) || vm.ISOSHA256 != "" || vm.ISOTemporary || vm.ISOCacheID != "" ||
		vm.UbuntuProfile != nil || vm.StoragePlacement != nil || vm.ISOStorageID != "" || !vm.Valid(id) ||
		(iso.Catalog == nil && (iso.Temporary || profile != nil || iso.Signature != nil)) ||
		(iso.Catalog != nil && (!media.ValidChecksum(iso.SHA256) || iso.Auth != nil)) {
		return Job{}, ErrInvalid
	}
	request, err := iso.Normalize()
	if err != nil {
		return Job{}, err
	}
	iso.Request = request
	if profile != nil {
		boot := vm
		boot.ISO, boot.ISOSHA256, boot.UbuntuProfile = request.Name, request.SHA256, profile
		if !boot.Valid(id) || profile.Network != nil && vm.NetworkVLAN == 0 {
			return Job{}, ErrUbuntuProfile
		}
	}
	public, err := publicISORequest(iso)
	if err != nil {
		return Job{}, err
	}
	var job Job
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if iso.Catalog == nil {
			if err := requireISOURL(ctx, tx, actor.OrganizationID, host, true); err != nil {
				return err
			}
		}
		if err := requireISOVerification(ctx, tx, actor.OrganizationID, host, iso.SHA512 != "", iso.Signature.ExpectedSigner()); err != nil {
			return err
		}
		if err := LockMediaSubmissions(ctx, tx, host); err != nil {
			return err
		}
		if err := bindVMPortGroup(ctx, tx, host, id, CreateVMWithMedia, &vm); err != nil {
			return err
		}
		if err := bindVMStoragePolicy(ctx, tx, actor, host, id, CreateVMWithMedia, &vm); err != nil {
			return err
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, CreateVMWithMedia, CatalogVMRequest{
			VMRequest: vm, Installation: public, Autoinstall: profile != nil,
		})
		if err != nil {
			return err
		}
		if created {
			if err := requireVMPlacement(ctx, tx, host, vm); err != nil {
				return err
			}
			if err := requireISOStore(ctx, tx, host, iso.StorageID); err != nil {
				return err
			}
		}
		if profile != nil {
			if created {
				if n := profile.Network; n != nil {
					if err := bindAddress(ctx, tx, actor, host, id, vm.Name, vm.NetworkVLAN, vm.NetworkGeneration, n.Address, n.Gateway, strings.Join(n.DNS, ",")); err != nil {
						return err
					}
				}
				var supported bool
				if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"ubuntuAutoinstall":true,"catalogVM":true}'
					AND (NOT $3::boolean OR capabilities @> '{"ubuntuStaticNetwork":true}')
 FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, profile.Network != nil).Scan(&supported); err != nil {
					return err
				}
				if !supported {
					return ErrUbuntuUnavailable
				}
			}
			if err := s.saveUbuntuProfile(ctx, tx, job.ID, *profile, created); err != nil {
				return err
			}
		}
		return s.saveSource(ctx, tx, job.ID, iso.Request, created)
	})
	return job, err
}

func (s *Service) createVMWithMedia(ctx context.Context, job Job, lease string) (agent.VMResult, error) {
	var request CatalogVMRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return agent.VMResult{}, err
	}
	if request.Autoinstall && job.InstallationDeadline != nil {
		return s.verifyUbuntuInstall(ctx, job)
	}
	verified := job.InstallationMedia
	if verified == nil || request.Peer != nil && !verified.Verified {
		if err := s.setInstallationPhase(ctx, job.ID, lease, "downloading", nil); err != nil {
			return agent.VMResult{}, err
		}
		var result media.Result
		var err error
		if request.Peer != nil {
			result, err = s.transferPeerISO(ctx, job, lease, request)
		} else {
			result, err = s.transferISO(ctx, job, lease, request.Installation)
		}
		if err != nil {
			return agent.VMResult{}, err
		}
		verified = &result
	}
	if verified.Name != request.Installation.Name || verified.StorageID != request.Installation.StorageID ||
		!verified.MatchesChecksums(request.Installation.SHA256, request.Installation.SHA512) ||
		!verified.MatchesPublisher(request.Installation.Signature) ||
		(request.Peer != nil && (!verified.Verified || verified.Policy == media.Temporary && verified.CacheID == "")) ||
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
	vm.ISOStorageID = verified.StorageID
	if request.Autoinstall {
		body, err := s.readUbuntuProfile(ctx, s.db, job.ID)
		if err != nil {
			return agent.VMResult{}, err
		}
		defer clear(body)
		var profile compute.UbuntuProfile
		if err := json.Unmarshal(body, &profile); err != nil {
			return agent.VMResult{}, err
		}
		vm.UbuntuProfile = &profile
	}
	result, err := s.provisionVM(ctx, job, vm)
	if err != nil || !request.Autoinstall {
		return result, err
	}
	return agent.VMResult{}, ubuntuPending{phase: ubuntuReady}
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
