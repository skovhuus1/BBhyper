package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

var migrationInspectSource = migrationStep[compute.LiveMigrationPreparation, compute.LiveMigrationSource]{
	path: "inspect-source", responseLimit: 64 << 10,
	identify: func(input compute.LiveMigrationPreparation) (cluster.Handoff, bool) {
		return input.Handoff, input.Valid()
	},
	confirm: func(input compute.LiveMigrationPreparation, output compute.LiveMigrationSource) bool {
		return output.ValidFor(input)
	},
}

type migrationInspectionReceipt struct {
	compute.LiveMigrationPreparation
	CPU      compute.LiveMigrationCPU `json:"cpu,omitzero"`
	PoolGUID string                   `json:"poolGuid,omitempty"`
}

var migrationInspectDiskDestination = migrationStep[compute.LiveMigrationDiskTarget, migrationInspectionReceipt]{
	path: "inspect-disk-destination", destination: true,
	identify: func(input compute.LiveMigrationDiskTarget) (cluster.Handoff, bool) {
		return input.Target.Preparation.Handoff, input.Valid()
	},
	confirm: func(input compute.LiveMigrationDiskTarget, output migrationInspectionReceipt) bool {
		return output.LiveMigrationPreparation == input.Target.Preparation && output.CPU == input.Target.CPU && output.PoolGUID == input.PoolGUID
	},
}

var migrationInspectDestination = migrationStep[compute.LiveMigrationTarget, migrationInspectionReceipt]{
	path: "inspect-destination", destination: true,
	identify: func(input compute.LiveMigrationTarget) (cluster.Handoff, bool) {
		return input.Preparation.Handoff, input.Valid()
	},
	confirm: func(input compute.LiveMigrationTarget, output migrationInspectionReceipt) bool {
		return output.LiveMigrationPreparation == input.Preparation && output.CPU == input.CPU
	},
}

func (ops LiveMigrationOperations) registerInspections(mux *http.ServeMux, agentID string, slots chan struct{}) {
	if ops.Peers != nil && ops.Peers.listenProbe != nil && ops.Peers.checkProbe != nil {
		ops.Peers.registerNetworkChecks(mux, agentID, slots)
	}
	if ops.InspectSource != nil {
		migrationInspectSource.register(mux, agentID, slots, 16<<10,
			func(ctx context.Context, input compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error) {
				report, err := ops.InspectSource(ctx, input)
				return report, migrationInspectionError(err)
			})
	}
	if ops.InspectDestination != nil {
		migrationInspectDestination.register(mux, agentID, slots, 1<<20,
			func(ctx context.Context, input compute.LiveMigrationTarget) (migrationInspectionReceipt, error) {
				return migrationInspectionReceipt{LiveMigrationPreparation: input.Preparation, CPU: input.CPU},
					migrationInspectionError(ops.InspectDestination(ctx, input))
			})
	}
	if ops.InspectDiskDestination != nil {
		migrationInspectDiskDestination.register(mux, agentID, slots, 1<<20,
			func(ctx context.Context, input compute.LiveMigrationDiskTarget) (migrationInspectionReceipt, error) {
				return migrationInspectionReceipt{LiveMigrationPreparation: input.Target.Preparation, CPU: input.Target.CPU,
					PoolGUID: input.PoolGUID}, migrationInspectionError(ops.InspectDiskDestination(ctx, input))
			})
	}
}

func migrationInspectionError(err error) error {
	switch {
	case errors.Is(err, compute.ErrFailoverStorage):
		return VMError{Code: "inspection_disk_unavailable"}
	case errors.Is(err, network.ErrGroupChanged), errors.Is(err, compute.ErrFailoverNetwork):
		return VMError{Code: "inspection_guest_network_unavailable"}
	case errors.Is(err, compute.ErrFailoverState):
		return VMError{Code: "inspection_unsupported_vm"}
	case errors.Is(err, compute.ErrFailoverDefinition):
		return VMError{Code: "inspection_definition_conflict"}
	case errors.Is(err, compute.ErrLiveMigrationDestinationBusy), errors.Is(err, compute.ErrVMRetired), errors.Is(err, compute.ErrVMStateLayout),
		errors.Is(err, storage.ErrVMVolumeChanged):
		return VMError{Code: "inspection_destination_busy"}
	case errors.Is(err, storage.ErrZFSUnavailable), errors.Is(err, storage.ErrZFSChangeBlocked):
		return VMError{Code: storage.VMStoragePoolUnavailable}
	case errors.Is(err, cluster.ErrOwnershipInHandoff):
		return VMError{Code: "inspection_handoff_pending"}
	default:
		return err
	}
}

func (c *Client) InspectLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error) {
	return migrationInspectSource.send(ctx, c, agentID, input)
}

func (c *Client) InspectLiveMigrationDestination(ctx context.Context, agentID string, input compute.LiveMigrationTarget) error {
	_, err := migrationInspectDestination.send(ctx, c, agentID, input)
	return err
}

func (c *Client) InspectLiveMigrationDiskDestination(ctx context.Context, agentID string, input compute.LiveMigrationDiskTarget) error {
	_, err := migrationInspectDiskDestination.send(ctx, c, agentID, input)
	return err
}
