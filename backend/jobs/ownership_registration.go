package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

const (
	RegisterVMOwner                    = "vm.ownership.register"
	vmOwnershipRegistrationUnconfirmed = "vm_ownership_registration_unconfirmed"
)

type VMOwnershipRegistrationRequest struct {
	VMID     string `json:"vmId"`
	Revision string `json:"revision"`
}

func (request VMOwnershipRegistrationRequest) Valid() bool {
	return agent.ValidID(request.VMID) && compute.ValidMediaDigest(request.Revision)
}

type VMOwnershipRegistrationWorker func(ctx context.Context, organization, host, operation string,
	request VMOwnershipRegistrationRequest,
) (cluster.Claim, error)

func (s *Service) SubmitVMOwnershipRegistration(ctx context.Context, actor auth.User, host, operation string,
	request VMOwnershipRegistrationRequest,
) (Job, error) {
	if s.registerVMOwner == nil {
		return Job{}, ErrLiveMigrationUnavailable
	}
	if !agent.ValidID(host) || !agent.ValidID(operation) || !request.Valid() {
		return Job{}, ErrInvalid
	}
	return s.submitPreparedVMChange(ctx, actor, host, operation, request.VMID, RegisterVMOwner, "vmPower", request,
		func(tx pgx.Tx, target string, prior json.RawMessage) error {
			if prior != nil {
				return nil
			}
			var vm agent.Resource
			err := tx.QueryRow(ctx, `SELECT observed_state FROM host_resources
				WHERE host_id=$1 AND external_id=$2 AND kind='vm' AND present AND observation_valid`,
				target, request.VMID).Scan(&vm)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if vm.ConfigurationRevision != request.Revision {
				return agent.VMError{Code: "vm_revision_changed"}
			}
			if vm.Status != "stopped" && vm.Status != "failed" {
				return agent.VMError{Code: "vm_ownership_requires_stopped"}
			}
			if !storage.ValidZFSGUID(vm.SystemDiskZFSPoolGUID) {
				return agent.VMError{Code: "vm_ownership_storage_unavailable"}
			}
			return nil
		})
}

func (s *Service) ResumeVMOwnershipRegistration(ctx context.Context, actor auth.User, id string) error {
	if s.registerVMOwner == nil {
		return ErrLiveMigrationUnavailable
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, RegisterVMOwner, "", ErrConflict)
}

func (s *Service) runVMOwnershipRegistration(ctx context.Context, job Job) (cluster.Claim, error) {
	var request VMOwnershipRegistrationRequest
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || s.registerVMOwner == nil {
		return cluster.Claim{}, agent.VMError{Code: "invalid_vm_ownership_registration"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	return s.registerVMOwner(work, job.OrganizationID, job.HostID, job.ID, request)
}

func vmOwnershipJobFailure(err error) (string, bool) {
	var remote agent.VMError
	if errors.As(err, &remote) {
		switch remote.Code {
		case "vm_revision_changed", "vm_ownership_conflict", "vm_ownership_requires_stopped", "vm_ownership_storage_unavailable",
			"vm_ownership_unsupported", "invalid_vm_ownership_registration":
			return remote.Code, false
		case "vm_ownership_boot_unconfirmed":
			return remote.Code, true
		}
	}
	if errors.Is(err, cluster.ErrOwnershipConflict) {
		return "vm_ownership_conflict", false
	}
	if errors.Is(err, cluster.ErrHostPlacementPaused) {
		return "host_placement_paused", false
	}
	if errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed) {
		return "vm_ownership_boot_unconfirmed", true
	}
	return vmOwnershipRegistrationUnconfirmed, true
}
