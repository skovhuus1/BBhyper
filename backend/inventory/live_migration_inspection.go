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
)

const migrationChecksConfirmed = "migration_checks_confirmed"

func (s *Service) InspectLiveMigrationDestination(ctx context.Context, organization, source, vm, destination string) (LiveMigrationDestination, error) {
	candidate, _, err := s.inspectLiveMigrationDestination(ctx, organization, source, vm, destination, compute.NewID())
	return candidate, err
}

func (s *Service) PrepareLiveMigration(ctx context.Context, organization string, input jobs.LiveMigrationSubmission) (jobs.LiveMigrationRequest, error) {
	candidate, request, err := s.inspectLiveMigrationDestination(ctx, organization, input.SourceHostID, input.VMID, input.DestinationHostID, input.ID)
	if err != nil {
		return jobs.LiveMigrationRequest{}, err
	}
	if candidate.Status != migrationChecksConfirmed {
		return jobs.LiveMigrationRequest{}, agent.VMError{Code: candidate.Status}
	}
	return request, nil
}

func (s *Service) inspectLiveMigrationDestination(ctx context.Context, organization, source, vm, destination, operation string) (LiveMigrationDestination, jobs.LiveMigrationRequest, error) {
	var request jobs.LiveMigrationRequest
	probe, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	observed, err := s.observeLiveMigrationDestinations(probe, organization, source, vm, destination)
	if err != nil {
		return LiveMigrationDestination{}, request, err
	}
	candidate := observed.view.Destinations[0]
	if observed.view.SourceIssue != "" {
		candidate.Status = observed.view.SourceIssue
		return candidate, request, nil
	}
	boot, confirmed := observed.boots[destination]
	if !confirmed {
		return candidate, request, nil
	}

	request.Preparation = compute.LiveMigrationPreparation{DefinitionRevision: observed.definitionRevision,
		Handoff: cluster.Handoff{ID: operation, Previous: observed.source, Destination: boot, LiveMigration: true}}
	request.Network, err = s.liveMigrationNetwork(probe, organization, source, destination, request.Preparation.Handoff)
	if errors.Is(err, cluster.ErrOwnershipConflict) {
		candidate.Status = "inspection_ownership_changed"
		return candidate, request, nil
	}
	if err != nil {
		return LiveMigrationDestination{}, request, err
	}
	request.SourceAddress, request.DestinationAddress = request.Network.Source.Address, request.Network.Destination.Address
	candidate.Status = s.inspectLiveMigrationHosts(probe, organization, source, &candidate, &request)
	if candidate.Status == migrationChecksConfirmed {
		candidate.ReviewRevision = request.ReviewRevision()
	}
	return candidate, request, nil
}

func (s *Service) inspectLiveMigrationHosts(ctx context.Context, organization, source string, candidate *LiveMigrationDestination,
	request *jobs.LiveMigrationRequest,
) string {
	input := request.Preparation
	from, sourceID, err := s.connectAgent(ctx, s.db, organization, source)
	if err != nil {
		return "source_inspection_unavailable"
	}
	defer from.Close()
	if sourceID != input.Handoff.Previous.Owner.NodeID {
		return "vm_owner_changed"
	}
	to, destinationID, err := s.connectAgent(ctx, s.db, organization, candidate.ID)
	if err != nil {
		return "destination_inspection_unavailable"
	}
	defer to.Close()
	if destinationID != input.Handoff.Destination.NodeID {
		return "host_boot_unconfirmed"
	}
	report, err := from.InspectLiveMigrationSource(ctx, sourceID, input)
	if err != nil {
		return liveMigrationInspectionStatus(err, "source_inspection_unavailable")
	}
	request.GuestUplinkSlots = report.GuestUplinkSlots
	target := compute.LiveMigrationTarget{Preparation: input, Definition: report.Definition, CPU: report.CPU, GuestUplinkSlots: report.GuestUplinkSlots}
	if err := to.InspectLiveMigrationDestination(ctx, destinationID, target); err != nil {
		status := liveMigrationInspectionStatus(err, "destination_inspection_unavailable")
		if status != "inspection_disk_unavailable" || !report.CPU.Valid() || !report.Definition.ZFSVolume.Valid() {
			return status
		}
		var placement jobs.LiveMigrationDiskPlacement
		var pool string
		err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var err error
			placement, pool, err = jobs.SelectLiveMigrationDisk(ctx, tx, organization, source, candidate.ID, report.Definition)
			return err
		})
		if err != nil {
			return liveMigrationInspectionStatus(err, "destination_inspection_unavailable")
		}
		if err := to.InspectLiveMigrationDiskDestination(ctx, destinationID, compute.LiveMigrationDiskTarget{
			Target: target, PoolGUID: placement.PoolGUID, Constraints: placement.Constraints,
		}); err != nil {
			return liveMigrationInspectionStatus(err, "destination_inspection_unavailable")
		}
		request.Disk, candidate.DiskPool = placement, pool
	}
	if !report.CPU.Valid() {
		return "storage_network_confirmed"
	}
	request.CPU = report.CPU
	network := request.Network
	if network.Source == (compute.LiveMigrationNetworkEndpoint{}) || network.Destination == (compute.LiveMigrationNetworkEndpoint{}) {
		return "cpu_storage_network_confirmed"
	}
	if !network.Valid() {
		return "inspection_migration_network_incompatible"
	}
	check := compute.LiveMigrationNetworkCheck{Preparation: input, Network: network}
	offer, err := to.OfferLiveMigrationNetwork(ctx, destinationID, check)
	if err != nil {
		return liveMigrationInspectionStatus(err, "inspection_migration_network_unverified")
	}
	if err := from.CheckLiveMigrationNetwork(ctx, sourceID, check, offer); err != nil {
		return liveMigrationInspectionStatus(err, "inspection_migration_network_unverified")
	}
	return migrationChecksConfirmed
}

func liveMigrationInspectionStatus(err error, fallback string) string {
	var failure agent.VMError
	if !errors.As(err, &failure) {
		return fallback
	}
	switch failure.Code {
	case "vm_zfs_pool_unavailable", "vm_storage_policy_mismatch", "vm_storage_policy_changed", "vm_disk_capacity",
		"inspection_disk_unavailable", "inspection_guest_network_unavailable", "inspection_unsupported_vm",
		"live_migration_guest_source_uplink_unavailable", "live_migration_guest_destination_uplink_unavailable",
		"inspection_definition_conflict", "inspection_destination_busy", "live_migration_cpu_unsupported",
		"live_migration_cpu_mismatch", "live_migration_cpu_unavailable", "live_migration_network_address",
		"live_migration_network_vlan", "live_migration_network_mtu", "live_migration_network_unreachable":
		return failure.Code
	case "inspection_handoff_pending":
		return "vm_handoff_pending"
	case "live_migration_ownership_conflict":
		return "inspection_ownership_changed"
	case "live_migration_not_ready":
		return "inspection_source_not_ready"
	default:
		return fallback
	}
}
