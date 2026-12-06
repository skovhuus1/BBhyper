package inventory

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func (s *Service) InspectLiveMigrationDestination(ctx context.Context, organization, source, vm, destination string) (LiveMigrationDestination, error) {
	probe, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	observed, err := s.observeLiveMigrationDestinations(probe, organization, source, vm, destination)
	if err != nil {
		return LiveMigrationDestination{}, err
	}
	candidate := observed.view.Destinations[0]
	if observed.view.SourceIssue != "" {
		candidate.Status = observed.view.SourceIssue
		return candidate, nil
	}
	boot, confirmed := observed.boots[destination]
	if !confirmed {
		return candidate, nil
	}

	input := compute.LiveMigrationPreparation{DefinitionRevision: observed.definitionRevision,
		Handoff: cluster.Handoff{ID: compute.NewID(), Previous: observed.source, Destination: boot, LiveMigration: true}}
	candidate.Status = s.inspectLiveMigrationHosts(probe, organization, source, destination, input)
	return candidate, nil
}

func (s *Service) inspectLiveMigrationHosts(ctx context.Context, organization, source, destination string, input compute.LiveMigrationPreparation) string {
	from, sourceID, err := s.connectAgent(ctx, s.db, organization, source)
	if err != nil {
		return "source_inspection_unavailable"
	}
	defer from.Close()
	if sourceID != input.Handoff.Previous.Owner.NodeID {
		return "vm_owner_changed"
	}
	to, destinationID, err := s.connectAgent(ctx, s.db, organization, destination)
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
	if err := to.InspectLiveMigrationDestination(ctx, destinationID, compute.LiveMigrationTarget{
		Preparation: input, Definition: report.Definition, CPU: report.CPU,
	}); err != nil {
		return liveMigrationInspectionStatus(err, "destination_inspection_unavailable")
	}
	if report.CPU.Valid() {
		return "cpu_storage_network_confirmed"
	}
	return "storage_network_confirmed"
}

func liveMigrationInspectionStatus(err error, fallback string) string {
	var failure agent.VMError
	if !errors.As(err, &failure) {
		return fallback
	}
	switch failure.Code {
	case "inspection_disk_unavailable", "inspection_guest_network_unavailable", "inspection_unsupported_vm",
		"inspection_definition_conflict", "inspection_destination_busy", "live_migration_cpu_unsupported",
		"live_migration_cpu_mismatch", "live_migration_cpu_unavailable":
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
