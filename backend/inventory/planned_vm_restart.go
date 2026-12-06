package inventory

import (
	"context"
	"errors"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
)

func (s *Service) preparePlannedVMRestart(ctx context.Context, client *agent.Client, nodeID, vmID string, input agent.PowerInput) error {
	config := s.liveMigrationQuorum
	if config == nil {
		return nil
	}
	plan, err := client.InspectPlannedVMRestart(ctx, nodeID, vmID, input)
	if err != nil || plan == nil {
		return err
	}
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, config.scope, config.connection)
	if err != nil {
		return plannedVMRestartAuthorityError(err)
	}
	defer closeQuorum()
	claim, err := authority.CommitPlannedVMRestart(ctx, *plan)
	if err != nil {
		return plannedVMRestartAuthorityError(err)
	}
	if claim != plan.Claim() {
		return agent.ErrProtocol
	}
	return client.AdoptPlannedVMRestart(ctx, nodeID, *plan)
}

func plannedVMRestartAuthorityError(err error) error {
	switch {
	case errors.Is(err, cluster.ErrPlannedVMRestartHA):
		return agent.VMError{Code: "vm_restart_ha_protected"}
	case errors.Is(err, cluster.ErrPlannedVMRestartAccess):
		return agent.VMError{Code: "vm_restart_quorum_permissions"}
	case errors.Is(err, cluster.ErrConsensusUnavailable), errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed),
		errors.Is(err, cluster.ErrOwnershipInHandoff):
		return agent.VMError{Code: "vm_restart_ownership_unconfirmed"}
	default:
		return agent.VMError{Code: "vm_ownership_unconfirmed"}
	}
}
