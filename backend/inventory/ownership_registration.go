package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type VMOwnershipRegistrationView struct {
	Status   string `json:"status"`
	Revision string `json:"revision,omitempty"`
	JobID    string `json:"jobId,omitempty"`
}

func (s *Service) VMOwnershipRegistration(ctx context.Context, organization, host, vm string) (VMOwnershipRegistrationView, error) {
	var view VMOwnershipRegistrationView
	var sourceID string
	var observed agent.Resource
	var reachable bool
	err := s.db.QueryRow(ctx, `SELECT host.agent_id::text,host.status='reachable' AND vm.observation_valid,vm.observed_state,
			COALESCE((SELECT id::text FROM jobs WHERE organization_id=$1 AND host_id=$2
				AND kind=$4 AND request->>'vmId'=$3 AND status IN ('queued','running','retrying','recovery_required') LIMIT 1),'')
		FROM host_connections host JOIN host_resources vm ON vm.host_id=host.id
		WHERE host.organization_id=$1 AND host.id=$2 AND vm.external_id=$3 AND vm.kind='vm' AND vm.present`,
		organization, host, vm, jobs.RegisterVMOwner).Scan(&sourceID, &reachable, &observed, &view.JobID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return view, ErrNotFound
	case err != nil:
		return view, err
	case view.JobID != "":
		view.Status = "pending"
	case s.liveMigrationQuorum == nil:
		view.Status = "quorum_unconfigured"
	case !reachable:
		view.Status = "source_unreachable"
	case !storage.ValidZFSGUID(observed.SystemDiskZFSPoolGUID):
		view.Status = "vm_ownership_storage_unavailable"
	default:
		view.Status, view.Revision = s.vmOwnershipRegistrationReadiness(ctx, sourceID, observed)
	}
	return view, nil
}

func (s *Service) vmOwnershipRegistrationReadiness(ctx context.Context, sourceID string, vm agent.Resource) (status, revision string) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	config := s.liveMigrationQuorum
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(probe, config.scope, config.connection)
	if err != nil {
		return "quorum_unavailable", ""
	}
	defer closeQuorum()
	ownership, err := authority.VMOwner(probe, vm.ExternalID)
	switch {
	case err == nil && ownership.Claim.Owner.NodeID == sourceID:
		return "registered", ""
	case err == nil:
		return "vm_ownership_conflict", ""
	case !errors.Is(err, cluster.ErrOwnershipMissing):
		return "quorum_unavailable", ""
	case vm.Status != "stopped" && vm.Status != "failed":
		return "vm_ownership_requires_stopped", ""
	case !compute.ValidMediaDigest(vm.ConfigurationRevision):
		return "vm_definition_unavailable", ""
	}
	if _, err := authority.VMRegistrationBoot(probe, vm.ExternalID, sourceID); err != nil {
		if errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed) {
			return "vm_ownership_boot_unconfirmed", ""
		}
		return "quorum_unavailable", ""
	}
	return "ready", vm.ConfigurationRevision
}

func (s *Service) RegisterVMOwner(ctx context.Context, organization, host string,
	request jobs.VMOwnershipRegistrationRequest,
) (cluster.Claim, error) {
	config := s.liveMigrationQuorum
	if config == nil {
		return cluster.Claim{}, jobs.ErrLiveMigrationUnavailable
	}
	remote, nodeID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return cluster.Claim{}, err
	}
	defer remote.Close()
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, config.scope, config.connection)
	if err != nil {
		return cluster.Claim{}, err
	}
	defer closeQuorum()
	claim, err := authority.RegisterInitialVMOwner(ctx, request.VMID, nodeID, func(claim cluster.Claim) error {
		return remote.ProtectVMOwnership(ctx, nodeID, compute.VMOwnershipRegistration{Claim: claim, Revision: request.Revision})
	})
	if err == nil {
		s.refreshAfterOperation(ctx, organization, host)
	}
	return claim, err
}
