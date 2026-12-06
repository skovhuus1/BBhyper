package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

const liveMigrationPath = "/v1/vm-live-migrations/"

// LiveMigrationOperations binds the controller endpoints to the compute
// engine's typed operations. Each operation still checks quorum locally.
type LiveMigrationOperations struct {
	InspectSource          func(context.Context, compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error)
	InspectDestination     func(context.Context, compute.LiveMigrationTarget) error
	InspectDiskDestination func(context.Context, compute.LiveMigrationDiskTarget) error
	PrepareSource          func(context.Context, compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error)
	PrepareDestination     func(context.Context, compute.LiveMigrationTarget) (compute.LiveMigrationVMRequest, error)
	ReserveDisk            func(context.Context, compute.LiveMigrationDiskTarget) (compute.LiveMigrationDiskReservation, error)
	OfferDisk              func(context.Context, compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskOffer, error)
	ConnectDisk            func(context.Context, compute.LiveMigrationDiskConnection) (compute.LiveMigrationDiskProgress, error)
	FinalizeDisk           func(context.Context, compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskFinalization, error)
	PrepareTLS             func(context.Context, compute.LiveMigrationVMRequest, bool) (compute.LiveMigrationTLSRequest, error)
	CheckSourceReady       func(context.Context, compute.LiveMigrationVMRequest) error
	ContinueSource         func(context.Context, compute.LiveMigrationVMRequest) error
	FenceSource            func(context.Context, compute.LiveMigrationVMRequest) (cluster.FenceProof, error)
	FenceDiskSource        func(context.Context, compute.LiveMigrationDiskFence) (cluster.FenceProof, error)
	CancelSource           func(context.Context, compute.LiveMigrationVMRequest) error
	CancelPreparedSource   func(context.Context, compute.LiveMigrationPreparation) error
	DiscardDestination     func(context.Context, compute.LiveMigrationPreparation) error
	ActivateDestination    func(context.Context, compute.LiveMigrationVMRequest) (compute.LiveMigrationActivation, error)
	Peers                  *LiveMigrationPeerOperations
}

func (ops *LiveMigrationOperations) complete() bool {
	return ops != nil && ops.PrepareSource != nil && ops.PrepareDestination != nil && ops.PrepareTLS != nil && ops.CheckSourceReady != nil &&
		ops.ContinueSource != nil && ops.FenceSource != nil && ops.CancelSource != nil &&
		ops.DiscardDestination != nil && ops.ActivateDestination != nil
}

type migrationStep[T, R any] struct {
	path          string
	destination   bool
	responseLimit int64
	identify      func(T) (cluster.Handoff, bool)
	confirm       func(T, R) bool
}

func migrationInvocation(input compute.LiveMigrationVMRequest) (cluster.Handoff, bool) {
	return input.Handoff, input.Valid()
}

func sameMigrationRequest[T comparable](input, result T) bool { return input == result }

func migrationTLSPreparation(path string, receiving bool) migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationTLSRequest] {
	return migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationTLSRequest]{
		path: path, destination: receiving, responseLimit: 8 << 10, identify: migrationInvocation,
		confirm: func(input compute.LiveMigrationVMRequest, result compute.LiveMigrationTLSRequest) bool {
			return result.ValidFor(input, receiving)
		},
	}
}

var (
	migrationSourceTLS      = migrationTLSPreparation("source-tls", false)
	migrationDestinationTLS = migrationTLSPreparation("destination-tls", true)
	migrationPrepareSource  = migrationStep[compute.LiveMigrationPreparation, compute.LiveMigrationSource]{
		path: "prepare-source", responseLimit: 64 << 10,
		identify: func(input compute.LiveMigrationPreparation) (cluster.Handoff, bool) {
			return input.Handoff, input.Valid()
		},
		confirm: func(input compute.LiveMigrationPreparation, result compute.LiveMigrationSource) bool {
			return result.ValidFor(input)
		},
	}
	migrationPrepare = migrationStep[compute.LiveMigrationTarget, compute.LiveMigrationVMRequest]{
		path: "prepare", destination: true,
		identify: func(input compute.LiveMigrationTarget) (cluster.Handoff, bool) {
			return input.Preparation.Handoff, input.Valid()
		},
		confirm: func(input compute.LiveMigrationTarget, result compute.LiveMigrationVMRequest) bool {
			return result.Valid() && result.Handoff == input.Preparation.Handoff &&
				result.DefinitionRevision == input.Preparation.DefinitionRevision && result.CPU == input.CPU &&
				result.DestinationDisk == input.Disk.Destination
		},
	}
	migrationReserveDisk = migrationStep[compute.LiveMigrationDiskTarget, compute.LiveMigrationDiskReservation]{
		path: "reserve-disk", destination: true,
		identify: func(input compute.LiveMigrationDiskTarget) (cluster.Handoff, bool) {
			return input.Target.Preparation.Handoff, input.Valid()
		},
		confirm: func(input compute.LiveMigrationDiskTarget, result compute.LiveMigrationDiskReservation) bool {
			return result.ValidFor(input)
		},
	}
	migrationOfferDisk = migrationStep[compute.LiveMigrationPeerPlan, compute.LiveMigrationDiskOffer]{
		path: "offer-disk", destination: true,
		identify: func(plan compute.LiveMigrationPeerPlan) (cluster.Handoff, bool) {
			return plan.Stream.Local.Handoff, plan.Stream.Receiving && plan.ValidDiskTransport()
		},
		confirm: func(plan compute.LiveMigrationPeerPlan, offer compute.LiveMigrationDiskOffer) bool {
			return offer.ValidFor(plan)
		},
	}
	migrationConnectDisk = migrationStep[compute.LiveMigrationDiskConnection, compute.LiveMigrationDiskProgress]{
		path: "connect-disk",
		identify: func(input compute.LiveMigrationDiskConnection) (cluster.Handoff, bool) {
			return input.Plan.Stream.Local.Handoff, input.Valid()
		},
		confirm: func(input compute.LiveMigrationDiskConnection, progress compute.LiveMigrationDiskProgress) bool {
			return progress.ValidFor(input)
		},
	}
	migrationFinalizeDisk = migrationStep[compute.LiveMigrationPeerPlan, compute.LiveMigrationDiskFinalization]{
		path: "finalize-disk", destination: true,
		identify: func(plan compute.LiveMigrationPeerPlan) (cluster.Handoff, bool) {
			return plan.Stream.Local.Handoff, plan.Stream.Receiving && plan.ValidDiskTransport()
		},
		confirm: func(plan compute.LiveMigrationPeerPlan, proof compute.LiveMigrationDiskFinalization) bool {
			return proof.ValidFor(plan)
		},
	}
	migrationReady = migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationVMRequest]{
		path: "source-ready", identify: migrationInvocation, confirm: sameMigrationRequest[compute.LiveMigrationVMRequest],
	}
	migrationContinue = migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationVMRequest]{
		path: "continue-source", identify: migrationInvocation, confirm: sameMigrationRequest[compute.LiveMigrationVMRequest],
	}
	migrationFence = migrationStep[compute.LiveMigrationVMRequest, cluster.FenceProof]{
		path: "fence-source", identify: migrationInvocation,
		confirm: func(input compute.LiveMigrationVMRequest, result cluster.FenceProof) bool {
			return result.Handoff == input.Handoff && result.Evidence == "live-source-retired:"+input.Invocation
		},
	}
	migrationFenceDisk = migrationStep[compute.LiveMigrationDiskFence, cluster.FenceProof]{
		path: "fence-disk-source",
		identify: func(input compute.LiveMigrationDiskFence) (cluster.Handoff, bool) {
			return input.Plan.Stream.Local.Handoff, input.Valid()
		},
		confirm: func(input compute.LiveMigrationDiskFence, result cluster.FenceProof) bool {
			vm := input.Plan.Stream.Local
			return result.Handoff == vm.Handoff && result.Evidence == "live-source-retired:"+vm.Invocation
		},
	}
	migrationCancel = migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationVMRequest]{
		path: "cancel-source", identify: migrationInvocation, confirm: sameMigrationRequest[compute.LiveMigrationVMRequest],
	}
	migrationCancelPrepared = migrationStep[compute.LiveMigrationPreparation, compute.LiveMigrationPreparation]{
		path: "cancel-prepared-source",
		identify: func(input compute.LiveMigrationPreparation) (cluster.Handoff, bool) {
			return input.Handoff, input.Valid()
		},
		confirm: sameMigrationRequest[compute.LiveMigrationPreparation],
	}
	migrationDiscard = migrationStep[compute.LiveMigrationPreparation, compute.LiveMigrationPreparation]{
		path: "discard", destination: true,
		identify: func(input compute.LiveMigrationPreparation) (cluster.Handoff, bool) {
			return input.Handoff, input.Valid()
		},
		confirm: sameMigrationRequest[compute.LiveMigrationPreparation],
	}
	migrationActivate = migrationStep[compute.LiveMigrationVMRequest, compute.LiveMigrationActivation]{
		path: "activate", destination: true, identify: migrationInvocation,
		confirm: func(input compute.LiveMigrationVMRequest, result compute.LiveMigrationActivation) bool {
			return result.ValidFor(input)
		},
	}
)

func (step migrationStep[T, R]) targets(move cluster.Handoff, agentID string) bool {
	if step.destination {
		return move.Destination.NodeID == agentID
	}
	return move.Previous.Owner.NodeID == agentID
}

func (step migrationStep[T, R]) register(mux *http.ServeMux, agentID string, slots chan struct{}, limit int64, run func(context.Context, T) (R, error)) {
	handler := boundedOperationHandler(agentID, slots, "invalid_live_migration",
		func(ctx context.Context, _ string, input T) (R, error) {
			result, err := run(ctx, input)
			if errors.Is(err, network.ErrGuestUplinkUnavailable) {
				if step.destination {
					return result, VMError{"live_migration_guest_destination_uplink_unavailable"}
				}
				return result, VMError{"live_migration_guest_source_uplink_unavailable"}
			}
			if err != nil {
				return result, liveMigrationOperationError(err)
			}
			if !step.confirm(input, result) {
				return result, ErrProtocol
			}
			return result, nil
		},
		func(id string, input T) bool {
			move, valid := step.identify(input)
			return valid && move.ID == id && step.targets(move, agentID)
		}, 32*time.Second, limit)
	mux.HandleFunc("PUT "+liveMigrationPath+"{id}/"+step.path, func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"live_migration_denied"})
			return
		}
		handler(w, r)
	})
}

func liveMigrationOperationError(err error) error {
	switch {
	case errors.Is(err, cluster.ErrConsensusUnavailable):
		return err
	case errors.Is(err, cluster.ErrOwnershipConflict):
		return VMError{"live_migration_ownership_conflict"}
	case errors.Is(err, compute.ErrLiveMigrationTransferFailed):
		return VMError{"live_migration_transfer_failed"}
	case errors.Is(err, compute.ErrFailoverNetwork):
		return VMError{"inspection_guest_network_unavailable"}
	case errors.Is(err, storage.ErrVMVolumeCapacity):
		return VMError{"vm_disk_capacity"}
	case errors.Is(err, storage.ErrVMStoragePolicyMismatch):
		return VMError{"vm_storage_policy_mismatch"}
	case errors.Is(err, compute.ErrLiveMigrationDiskReservation):
		return VMError{"live_migration_disk_unavailable"}
	case errors.Is(err, compute.ErrLiveMigrationCPUUnsupported):
		return VMError{"live_migration_cpu_unsupported"}
	case errors.Is(err, compute.ErrLiveMigrationCPUMismatch):
		return VMError{"live_migration_cpu_mismatch"}
	case errors.Is(err, compute.ErrLiveMigrationCPUUnavailable):
		return VMError{"live_migration_cpu_unavailable"}
	case errors.Is(err, compute.ErrLiveMigrationNetworkAddress):
		return VMError{"live_migration_network_address"}
	case errors.Is(err, compute.ErrLiveMigrationNetworkVLAN):
		return VMError{"live_migration_network_vlan"}
	case errors.Is(err, compute.ErrLiveMigrationNetworkMTU):
		return VMError{"live_migration_network_mtu"}
	case errors.Is(err, compute.ErrLiveMigrationNetworkDown):
		return VMError{"live_migration_network_unreachable"}
	case errors.Is(err, cluster.ErrLiveMigrationNotReady):
		return VMError{"live_migration_not_ready"}
	default:
		return err
	}
}

func acknowledgeMigration[T any](run func(context.Context, T) error) func(context.Context, T) (T, error) {
	return func(ctx context.Context, input T) (T, error) {
		return input, run(ctx, input)
	}
}

func (ops LiveMigrationOperations) register(mux *http.ServeMux, agentID string) {
	const commandLimit = 16 << 10
	slots := make(chan struct{}, 2)
	ops.registerInspections(mux, agentID, slots)
	migrationPrepareSource.register(mux, agentID, slots, commandLimit, ops.PrepareSource)
	migrationPrepare.register(mux, agentID, slots, 1<<20, ops.PrepareDestination)
	if ops.ReserveDisk != nil {
		migrationReserveDisk.register(mux, agentID, slots, 1<<20, ops.ReserveDisk)
	}
	if ops.OfferDisk != nil {
		migrationOfferDisk.register(mux, agentID, slots, 32<<10, ops.OfferDisk)
	}
	if ops.ConnectDisk != nil {
		migrationConnectDisk.register(mux, agentID, slots, 32<<10, ops.ConnectDisk)
	}
	if ops.FinalizeDisk != nil {
		migrationFinalizeDisk.register(mux, agentID, slots, 32<<10, ops.FinalizeDisk)
	}
	migrationSourceTLS.register(mux, agentID, slots, commandLimit,
		func(ctx context.Context, input compute.LiveMigrationVMRequest) (compute.LiveMigrationTLSRequest, error) {
			return ops.PrepareTLS(ctx, input, false)
		})
	migrationDestinationTLS.register(mux, agentID, slots, commandLimit,
		func(ctx context.Context, input compute.LiveMigrationVMRequest) (compute.LiveMigrationTLSRequest, error) {
			return ops.PrepareTLS(ctx, input, true)
		})
	migrationReady.register(mux, agentID, slots, commandLimit, acknowledgeMigration(ops.CheckSourceReady))
	migrationContinue.register(mux, agentID, slots, commandLimit, acknowledgeMigration(ops.ContinueSource))
	migrationFence.register(mux, agentID, slots, commandLimit,
		func(ctx context.Context, input compute.LiveMigrationVMRequest) (cluster.FenceProof, error) {
			result, err := ops.FenceSource(ctx, input)
			if err == nil && result.Handoff == input.Handoff && result.Evidence == "live-source-retired:"+input.Invocation {
				ops.Peers.retire(input.Handoff, false)
			}
			return result, err
		})
	if ops.FenceDiskSource != nil {
		migrationFenceDisk.register(mux, agentID, slots, 32<<10,
			func(ctx context.Context, input compute.LiveMigrationDiskFence) (cluster.FenceProof, error) {
				result, err := ops.FenceDiskSource(ctx, input)
				if err == nil && migrationFenceDisk.confirm(input, result) {
					ops.Peers.retire(input.Plan.Stream.Local.Handoff, false)
				}
				return result, err
			})
	}
	migrationCancel.register(mux, agentID, slots, commandLimit,
		acknowledgeMigration(func(ctx context.Context, input compute.LiveMigrationVMRequest) error {
			if err := ops.CancelSource(ctx, input); err != nil {
				return err
			}
			ops.Peers.retire(input.Handoff, false)
			return nil
		}))
	if ops.CancelPreparedSource != nil {
		migrationCancelPrepared.register(mux, agentID, slots, commandLimit,
			acknowledgeMigration(func(ctx context.Context, input compute.LiveMigrationPreparation) error {
				if err := ops.CancelPreparedSource(ctx, input); err != nil {
					return err
				}
				ops.Peers.retire(input.Handoff, false)
				return nil
			}))
	}
	migrationDiscard.register(mux, agentID, slots, commandLimit,
		acknowledgeMigration(func(ctx context.Context, input compute.LiveMigrationPreparation) error {
			if err := ops.DiscardDestination(ctx, input); err != nil {
				return err
			}
			ops.Peers.retire(input.Handoff, true)
			return nil
		}))
	migrationActivate.register(mux, agentID, slots, commandLimit,
		func(ctx context.Context, input compute.LiveMigrationVMRequest) (compute.LiveMigrationActivation, error) {
			result, err := ops.ActivateDestination(ctx, input)
			if err == nil && result.ValidFor(input) {
				ops.Peers.retire(input.Handoff, true)
			}
			return result, err
		})
	if ops.Peers != nil {
		ops.Peers.register(mux, agentID)
	}
}

func (step migrationStep[T, R]) send(ctx context.Context, c *Client, agentID string, input T) (R, error) {
	var empty, result R
	move, valid := step.identify(input)
	if !valid || !step.targets(move, agentID) {
		return empty, ErrProtocol
	}
	limit := step.responseLimit
	if limit == 0 {
		limit = 4096
	}
	if err := c.jsonOperationLimit(ctx, agentID, liveMigrationPath+move.ID+"/"+step.path, input, &result, limit); err != nil {
		return empty, err
	}
	if !step.confirm(input, result) {
		return empty, ErrProtocol
	}
	return result, nil
}

func (c *Client) PrepareLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error) {
	return migrationPrepareSource.send(ctx, c, agentID, input)
}

func (c *Client) PrepareLiveMigrationDestination(ctx context.Context, agentID string, input compute.LiveMigrationTarget) (compute.LiveMigrationVMRequest, error) {
	return migrationPrepare.send(ctx, c, agentID, input)
}

func (c *Client) ReserveLiveMigrationDestinationDisk(ctx context.Context, agentID string, input compute.LiveMigrationDiskTarget) (compute.LiveMigrationDiskReservation, error) {
	return migrationReserveDisk.send(ctx, c, agentID, input)
}

func (c *Client) OfferLiveMigrationDisk(ctx context.Context, agentID string, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskOffer, error) {
	return migrationOfferDisk.send(ctx, c, agentID, plan)
}

func (c *Client) ConnectLiveMigrationDisk(ctx context.Context, agentID string, input compute.LiveMigrationDiskConnection) (compute.LiveMigrationDiskProgress, error) {
	return migrationConnectDisk.send(ctx, c, agentID, input)
}

func (c *Client) FinalizeLiveMigrationDisk(ctx context.Context, agentID string, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskFinalization, error) {
	return migrationFinalizeDisk.send(ctx, c, agentID, plan)
}

func (c *Client) PrepareLiveMigrationTLS(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest, receiving bool) (compute.LiveMigrationTLSRequest, error) {
	if receiving {
		return migrationDestinationTLS.send(ctx, c, agentID, input)
	}
	return migrationSourceTLS.send(ctx, c, agentID, input)
}

func (c *Client) CheckLiveMigrationSourceReady(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest) error {
	_, err := migrationReady.send(ctx, c, agentID, input)
	return err
}

func (c *Client) ContinueLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest) error {
	_, err := migrationContinue.send(ctx, c, agentID, input)
	return err
}

func (c *Client) FenceLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest) (cluster.FenceProof, error) {
	return migrationFence.send(ctx, c, agentID, input)
}

func (c *Client) FenceLiveMigrationSourceWithDisk(ctx context.Context, agentID string, input compute.LiveMigrationDiskFence) (cluster.FenceProof, error) {
	return migrationFenceDisk.send(ctx, c, agentID, input)
}

func (c *Client) CancelLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest) error {
	_, err := migrationCancel.send(ctx, c, agentID, input)
	return err
}

func (c *Client) CancelPreparedLiveMigrationSource(ctx context.Context, agentID string, input compute.LiveMigrationPreparation) error {
	_, err := migrationCancelPrepared.send(ctx, c, agentID, input)
	return err
}

func (c *Client) DiscardLiveMigrationDestination(ctx context.Context, agentID string, input compute.LiveMigrationPreparation) error {
	_, err := migrationDiscard.send(ctx, c, agentID, input)
	return err
}

func (c *Client) ActivateLiveMigrationDestination(ctx context.Context, agentID string, input compute.LiveMigrationVMRequest) (compute.LiveMigrationActivation, error) {
	return migrationActivate.send(ctx, c, agentID, input)
}
