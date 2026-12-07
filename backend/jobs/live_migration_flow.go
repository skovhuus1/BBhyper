package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

const (
	liveMigrationReserved            = "reserved"
	liveMigrationSourcePrepared      = "source-prepared"
	liveMigrationDiskReserved        = "disk-reserved"
	liveMigrationDestinationPrepared = "destination-prepared"
	liveMigrationCertified           = "certified"
	liveMigrationDiskOffered         = "disk-offered"
	liveMigrationDiskSynchronized    = "disk-synchronized"
	liveMigrationTransferQueued      = "transfer-queued"
	liveMigrationCutover             = "cutover"
	liveMigrationContinued           = "continued"
	liveMigrationDiskFinalized       = "disk-finalized"
	liveMigrationOwnershipCommitted  = "ownership-committed"
	LiveMigrationCompleted           = "completed"
)

var (
	liveMigrationFlowStages = [...]string{"", liveMigrationReserved, liveMigrationSourcePrepared, liveMigrationDestinationPrepared,
		liveMigrationCertified, liveMigrationTransferQueued, liveMigrationCutover, liveMigrationContinued,
		liveMigrationOwnershipCommitted, LiveMigrationCompleted}
	liveMigrationDiskStages = [...]string{"", liveMigrationReserved, liveMigrationSourcePrepared, liveMigrationDiskReserved, liveMigrationDestinationPrepared,
		liveMigrationCertified, liveMigrationDiskOffered, liveMigrationDiskSynchronized, liveMigrationTransferQueued,
		liveMigrationCutover, liveMigrationContinued, liveMigrationDiskFinalized, liveMigrationOwnershipCommitted, LiveMigrationCompleted}
	ErrLiveMigrationPeerUnconfirmed = errors.New("the migration transfer has no confirmed peer connection")
	errLiveMigrationDiskCopying     = errors.New("the migration disk mirror is still copying")
)

type LiveMigrationDiskPlacement struct {
	PoolGUID    string                       `json:"poolGuid"`
	Constraints storage.VMStorageConstraints `json:"constraints"`
}

func liveMigrationStages(disk bool) []string {
	if disk {
		return liveMigrationDiskStages[:]
	}
	return liveMigrationFlowStages[:]
}

// LiveMigrationRequest is the controller's immutable reservation. Addresses
// come from the validated migration network selected for these two hosts.
type LiveMigrationRequest struct {
	Preparation        compute.LiveMigrationPreparation `json:"preparation"`
	SourceAddress      netip.Addr                       `json:"sourceAddress"`
	DestinationAddress netip.Addr                       `json:"destinationAddress"`
	Network            compute.LiveMigrationNetwork     `json:"network,omitzero"`
	CPU                compute.LiveMigrationCPU         `json:"cpu,omitzero"`
	Disk               LiveMigrationDiskPlacement       `json:"disk,omitzero"`
	GuestUplinkSlots   uint16                           `json:"guestUplinkSlots,omitempty"`
}

func (request LiveMigrationRequest) Valid() bool {
	return request.Preparation.Valid() && compute.ValidLiveMigrationPeerAddresses(request.SourceAddress, request.DestinationAddress) &&
		(request.Network == (compute.LiveMigrationNetwork{}) || request.Network.Matches(request.SourceAddress, request.DestinationAddress)) &&
		(request.CPU == (compute.LiveMigrationCPU{}) || request.CPU.Valid()) &&
		(!request.usesSeparateDisk() || storage.ValidZFSGUID(request.Disk.PoolGUID) && request.Disk.Constraints.Valid() &&
			request.Network.Valid() && request.CPU.Valid())
}

func (request LiveMigrationRequest) usesSeparateDisk() bool {
	return request.Disk != (LiveMigrationDiskPlacement{})
}

func (request LiveMigrationRequest) diskTarget(source compute.LiveMigrationSource) compute.LiveMigrationDiskTarget {
	return compute.LiveMigrationDiskTarget{Target: compute.LiveMigrationTarget{Preparation: request.Preparation,
		Definition: source.Definition, CPU: source.CPU, GuestUplinkSlots: source.GuestUplinkSlots},
		PoolGUID: request.Disk.PoolGUID, Constraints: request.Disk.Constraints}
}

// ReviewRevision binds a confirmation to the observed plan, independently of
// the request identifier used to inspect it or submit the job.
func (request LiveMigrationRequest) ReviewRevision() string {
	request.Preparation.Handoff.ID = ""
	encoded, _ := json.Marshal(request)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

type LiveMigrationCertificates struct {
	Source      compute.LiveMigrationTLSCertificate `json:"source"`
	Destination compute.LiveMigrationTLSCertificate `json:"destination"`
}

// LiveMigrationCheckpoint contains only agreed inputs and confirmed results.
// The short-lived peer admission secret stays with the two agents and is not
// stored in job progress.
type LiveMigrationCheckpoint struct {
	Phase            string                                 `json:"phase"`
	Source           compute.LiveMigrationSource            `json:"source,omitzero"`
	Destination      compute.LiveMigrationVMRequest         `json:"destination,omitzero"`
	Certificates     *LiveMigrationCertificates             `json:"certificates,omitempty"`
	DiskReservation  *compute.LiveMigrationDiskReservation  `json:"diskReservation,omitempty"`
	DiskOffer        compute.LiveMigrationDiskOffer         `json:"diskOffer,omitzero"`
	DiskFinalization *compute.LiveMigrationDiskFinalization `json:"diskFinalization,omitempty"`
	DestinationClaim cluster.Claim                          `json:"destinationClaim,omitzero"`
	Activation       compute.LiveMigrationActivation        `json:"activation,omitzero"`
}

func (checkpoint LiveMigrationCheckpoint) ValidFor(request LiveMigrationRequest) bool {
	stages := liveMigrationStages(request.usesSeparateDisk())
	index := slices.Index(stages, checkpoint.Phase)
	if !request.Valid() || index < 0 {
		return false
	}
	reached := func(phase string) bool {
		position := slices.Index(stages, phase)
		return position >= 0 && index >= position
	}
	if reached(liveMigrationSourcePrepared) {
		if !checkpoint.Source.ValidFor(request.Preparation) || (request.CPU.Valid() && checkpoint.Source.CPU != request.CPU) ||
			request.GuestUplinkSlots&^checkpoint.Source.GuestUplinkSlots != 0 {
			return false
		}
	} else if checkpoint.Source != (compute.LiveMigrationSource{}) {
		return false
	}
	if reached(liveMigrationDiskReserved) {
		if checkpoint.DiskReservation == nil || !checkpoint.DiskReservation.ValidFor(request.diskTarget(checkpoint.Source)) {
			return false
		}
	} else if checkpoint.DiskReservation != nil {
		return false
	}
	if reached(liveMigrationDestinationPrepared) {
		if !matchesLiveMigrationDestination(request, checkpoint.Destination) || checkpoint.Destination.CPU != checkpoint.Source.CPU {
			return false
		}
		if request.usesSeparateDisk() && checkpoint.Destination.DestinationDisk != checkpoint.DiskReservation.Destination {
			return false
		}
	} else if checkpoint.Destination != (compute.LiveMigrationVMRequest{}) {
		return false
	}
	if reached(liveMigrationCertified) {
		if checkpoint.Certificates == nil || !bytes.Equal(checkpoint.Certificates.Source.Authority, checkpoint.Certificates.Destination.Authority) {
			return false
		}
		source, destination := checkpoint.peerPlans(request)
		if !source.Valid() || !destination.Valid() {
			return false
		}
	} else if checkpoint.Certificates != nil {
		return false
	}
	if reached(liveMigrationDiskOffered) {
		source, _ := checkpoint.peerPlans(request)
		if !checkpoint.DiskOffer.ValidFor(source) {
			return false
		}
	} else if checkpoint.DiskOffer != (compute.LiveMigrationDiskOffer{}) {
		return false
	}
	if reached(liveMigrationDiskFinalized) {
		if checkpoint.DiskFinalization == nil {
			return false
		}
		source, _ := checkpoint.peerPlans(request)
		fence := compute.LiveMigrationDiskFence{Plan: source, Proof: *checkpoint.DiskFinalization}
		if !fence.Valid() {
			return false
		}
	} else if checkpoint.DiskFinalization != nil {
		return false
	}
	if reached(liveMigrationOwnershipCommitted) {
		if !matchesLiveMigrationClaim(request, checkpoint.DestinationClaim) {
			return false
		}
	} else if checkpoint.DestinationClaim != (cluster.Claim{}) {
		return false
	}
	if checkpoint.Phase == LiveMigrationCompleted {
		return checkpoint.Activation.ValidFor(checkpoint.Destination) && checkpoint.Activation.Ownership == checkpoint.DestinationClaim
	}
	return checkpoint.Activation == (compute.LiveMigrationActivation{})
}

func matchesLiveMigrationDestination(request LiveMigrationRequest, destination compute.LiveMigrationVMRequest) bool {
	return destination.Valid() && destination.Handoff == request.Preparation.Handoff &&
		destination.DefinitionRevision == request.Preparation.DefinitionRevision &&
		destination.DestinationDisk.Valid() == request.usesSeparateDisk()
}

func matchesLiveMigrationClaim(request LiveMigrationRequest, claim cluster.Claim) bool {
	move := request.Preparation.Handoff
	return claim.Valid() && claim.VM == move.Previous.VM && claim.Owner == move.Destination && claim.Generation == move.Previous.Generation+1
}

func (checkpoint LiveMigrationCheckpoint) peerPlans(request LiveMigrationRequest) (compute.LiveMigrationPeerPlan, compute.LiveMigrationPeerPlan) {
	source := compute.LiveMigrationPeerPlan{Source: request.SourceAddress, Destination: request.DestinationAddress, Network: request.Network}
	destination := source
	source.Stream = compute.LiveMigrationStream{Local: checkpoint.Source.Request, Peer: checkpoint.Destination,
		TLS: checkpoint.Certificates.Source, PeerCertificate: checkpoint.Certificates.Destination.Certificate}
	destination.Stream = compute.LiveMigrationStream{Local: checkpoint.Destination, Peer: checkpoint.Source.Request, Receiving: true,
		TLS: checkpoint.Certificates.Destination, PeerCertificate: checkpoint.Certificates.Source.Certificate}
	return source, destination
}

type liveMigrationQuorum interface {
	ReserveLiveMigration(context.Context, cluster.Handoff) error
	SealLiveMigrationCutover(context.Context, cluster.Handoff, func(context.Context, cluster.Handoff) error) error
	CommitLiveMigration(context.Context, cluster.Handoff, cluster.Fencer) (cluster.Claim, error)
	BeginLiveMigrationCancellation(context.Context, cluster.Handoff) error
	CancelLiveMigration(context.Context, cluster.Handoff, func(context.Context, cluster.Handoff) error, func(context.Context, cluster.Handoff) error) error
}

type liveMigrationSourceHost interface {
	PrepareLiveMigrationSource(context.Context, string, compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error)
	PrepareLiveMigrationTLS(context.Context, string, compute.LiveMigrationVMRequest, bool) (compute.LiveMigrationTLSRequest, error)
	ConnectLiveMigrationPeer(context.Context, string, agent.LiveMigrationPeerConnection) (agent.LiveMigrationPeerStatus, error)
	LiveMigrationPeerStatus(context.Context, string, compute.LiveMigrationPeerPlan) (agent.LiveMigrationPeerStatus, error)
	CheckLiveMigrationSourceReady(context.Context, string, compute.LiveMigrationVMRequest) error
	ContinueLiveMigrationSource(context.Context, string, compute.LiveMigrationVMRequest) error
	FenceLiveMigrationSource(context.Context, string, compute.LiveMigrationVMRequest) (cluster.FenceProof, error)
	ConnectLiveMigrationDisk(context.Context, string, compute.LiveMigrationDiskConnection) (compute.LiveMigrationDiskProgress, error)
	FenceLiveMigrationSourceWithDisk(context.Context, string, compute.LiveMigrationDiskFence) (cluster.FenceProof, error)
	CancelPreparedLiveMigrationSource(context.Context, string, compute.LiveMigrationPreparation) error
}

type liveMigrationDestinationHost interface {
	PrepareLiveMigrationDestination(context.Context, string, compute.LiveMigrationTarget) (compute.LiveMigrationVMRequest, error)
	PrepareLiveMigrationTLS(context.Context, string, compute.LiveMigrationVMRequest, bool) (compute.LiveMigrationTLSRequest, error)
	OfferLiveMigrationPeer(context.Context, string, compute.LiveMigrationPeerPlan) (compute.LiveMigrationPeerOffer, error)
	ReserveLiveMigrationDestinationDisk(context.Context, string, compute.LiveMigrationDiskTarget) (compute.LiveMigrationDiskReservation, error)
	OfferLiveMigrationDisk(context.Context, string, compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskOffer, error)
	FinalizeLiveMigrationDisk(context.Context, string, compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskFinalization, error)
	ActivateLiveMigrationDestination(context.Context, string, compute.LiveMigrationVMRequest) (compute.LiveMigrationActivation, error)
	DiscardLiveMigrationDestination(context.Context, string, compute.LiveMigrationPreparation) error
}

type liveMigrationFenceFunc func(context.Context, cluster.Handoff) (cluster.FenceProof, error)

func (fence liveMigrationFenceFunc) Fence(ctx context.Context, move cluster.Handoff) (cluster.FenceProof, error) {
	return fence(ctx, move)
}

// LiveMigrationFlow runs the controller part of a migration. The job worker
// supplies the store for the selected quorum and independent authenticated
// clients for the two named hosts.
type LiveMigrationFlow struct {
	Quorum      liveMigrationQuorum
	Source      liveMigrationSourceHost
	Destination liveMigrationDestinationHost
	beforePhase func(context.Context, string) error
}

// Run advances one confirmed phase at a time and calls save before continuing.
// A caller must commit checkpoints monotonically under its job lock. If save
// fails, retry from the last durable checkpoint with the same request.
func (flow LiveMigrationFlow) Run(ctx context.Context, request LiveMigrationRequest, checkpoint LiveMigrationCheckpoint,
	save func(context.Context, LiveMigrationCheckpoint) error,
) (LiveMigrationCheckpoint, error) {
	if flow.Quorum == nil || flow.Source == nil || flow.Destination == nil || save == nil || !checkpoint.ValidFor(request) {
		return checkpoint, ErrInvalid
	}
	for checkpoint.Phase != LiveMigrationCompleted {
		if err := ctx.Err(); err != nil {
			return checkpoint, err
		}
		if flow.beforePhase != nil {
			if err := flow.beforePhase(ctx, checkpoint.Phase); err != nil {
				return checkpoint, err
			}
		}
		next, err := flow.advance(ctx, request, checkpoint)
		if err != nil {
			return checkpoint, err
		}
		if !next.ValidFor(request) {
			return checkpoint, agent.ErrProtocol
		}
		if err := save(ctx, next); err != nil {
			return checkpoint, err
		}
		checkpoint = next
	}
	return checkpoint, nil
}

// cancel lets quorum arbitrate with cutover before either host can be changed.
// Both host methods recover from a lost preparation or cancellation response.
func (flow LiveMigrationFlow) cancel(ctx context.Context, request LiveMigrationRequest) error {
	if flow.Quorum == nil || flow.Source == nil || flow.Destination == nil || !request.Valid() {
		return ErrInvalid
	}
	input := request.Preparation
	if err := flow.Quorum.BeginLiveMigrationCancellation(ctx, input.Handoff); err != nil {
		return err
	}
	return flow.Quorum.CancelLiveMigration(ctx, input.Handoff, func(ctx context.Context, move cluster.Handoff) error {
		if move != input.Handoff {
			return cluster.ErrOwnershipConflict
		}
		return flow.Source.CancelPreparedLiveMigrationSource(ctx, move.Previous.Owner.NodeID, input)
	}, func(ctx context.Context, move cluster.Handoff) error {
		if move != input.Handoff {
			return cluster.ErrOwnershipConflict
		}
		return flow.Destination.DiscardLiveMigrationDestination(ctx, move.Destination.NodeID, input)
	})
}

func (flow LiveMigrationFlow) advance(ctx context.Context, request LiveMigrationRequest, checkpoint LiveMigrationCheckpoint) (LiveMigrationCheckpoint, error) {
	move := request.Preparation.Handoff
	sourceID, destinationID := move.Previous.Owner.NodeID, move.Destination.NodeID
	next := checkpoint
	var err error
	switch checkpoint.Phase {
	case "":
		err = flow.Quorum.ReserveLiveMigration(ctx, move)
		next.Phase = liveMigrationReserved
	case liveMigrationReserved:
		next.Source, err = flow.Source.PrepareLiveMigrationSource(ctx, sourceID, request.Preparation)
		if err == nil && request.CPU.Valid() && next.Source.CPU != request.CPU {
			return checkpoint, agent.VMError{Code: "live_migration_cpu_mismatch"}
		}
		if err == nil && request.GuestUplinkSlots&^next.Source.GuestUplinkSlots != 0 {
			return checkpoint, agent.VMError{Code: "live_migration_guest_source_uplink_unavailable"}
		}
		next.Phase = liveMigrationSourcePrepared
	case liveMigrationSourcePrepared:
		if request.usesSeparateDisk() {
			plan := request.diskTarget(checkpoint.Source)
			receipt, err := flow.Destination.ReserveLiveMigrationDestinationDisk(ctx, destinationID, plan)
			if err != nil {
				return checkpoint, err
			}
			if !receipt.ValidFor(plan) {
				return checkpoint, agent.ErrProtocol
			}
			next.DiskReservation = &receipt
			next.Phase = liveMigrationDiskReserved
			break
		}
		fallthrough
	case liveMigrationDiskReserved:
		target := compute.LiveMigrationTarget{Preparation: request.Preparation, Definition: checkpoint.Source.Definition,
			CPU: checkpoint.Source.CPU, GuestUplinkSlots: checkpoint.Source.GuestUplinkSlots}
		if checkpoint.DiskReservation != nil {
			target.Disk = *checkpoint.DiskReservation
		}
		next.Destination, err = flow.Destination.PrepareLiveMigrationDestination(ctx, destinationID, target)
		next.Phase = liveMigrationDestinationPrepared
	case liveMigrationDestinationPrepared:
		next.Certificates, err = flow.certify(ctx, request, checkpoint)
		next.Phase = liveMigrationCertified
	case liveMigrationCertified:
		if request.usesSeparateDisk() {
			_, plan := checkpoint.peerPlans(request)
			next.DiskOffer, err = flow.Destination.OfferLiveMigrationDisk(ctx, destinationID, plan)
			next.Phase = liveMigrationDiskOffered
			break
		}
		fallthrough
	case liveMigrationDiskSynchronized:
		err = flow.queueTransfer(ctx, request, checkpoint)
		next.Phase = liveMigrationTransferQueued
	case liveMigrationDiskOffered:
		plan, _ := checkpoint.peerPlans(request)
		connection := compute.LiveMigrationDiskConnection{Plan: plan, Offer: checkpoint.DiskOffer}
		progress, err := flow.Source.ConnectLiveMigrationDisk(ctx, sourceID, connection)
		if err != nil {
			return checkpoint, err
		}
		if !progress.ValidFor(connection) {
			return checkpoint, agent.ErrProtocol
		}
		if progress.State != compute.LiveMigrationDiskSynchronized {
			return checkpoint, errLiveMigrationDiskCopying
		}
		next.Phase = liveMigrationDiskSynchronized
	case liveMigrationTransferQueued:
		err = flow.Quorum.SealLiveMigrationCutover(ctx, move, func(ctx context.Context, handoff cluster.Handoff) error {
			if handoff != move {
				return cluster.ErrOwnershipConflict
			}
			return flow.Source.CheckLiveMigrationSourceReady(ctx, sourceID, checkpoint.Source.Request)
		})
		next.Phase = liveMigrationCutover
	case liveMigrationCutover:
		err = flow.Source.ContinueLiveMigrationSource(ctx, sourceID, checkpoint.Source.Request)
		next.Phase = liveMigrationContinued
	case liveMigrationContinued:
		if request.usesSeparateDisk() {
			_, plan := checkpoint.peerPlans(request)
			proof, err := flow.Destination.FinalizeLiveMigrationDisk(ctx, destinationID, plan)
			if err != nil {
				return checkpoint, err
			}
			if !proof.ValidFor(plan) {
				return checkpoint, agent.ErrProtocol
			}
			next.DiskFinalization = &proof
			next.Phase = liveMigrationDiskFinalized
			break
		}
		fallthrough
	case liveMigrationDiskFinalized:
		next.DestinationClaim, err = flow.Quorum.CommitLiveMigration(ctx, move, liveMigrationFenceFunc(func(ctx context.Context, handoff cluster.Handoff) (cluster.FenceProof, error) {
			if handoff != move {
				return cluster.FenceProof{}, cluster.ErrOwnershipConflict
			}
			if request.usesSeparateDisk() {
				plan, _ := checkpoint.peerPlans(request)
				return flow.Source.FenceLiveMigrationSourceWithDisk(ctx, sourceID,
					compute.LiveMigrationDiskFence{Plan: plan, Proof: *checkpoint.DiskFinalization})
			}
			return flow.Source.FenceLiveMigrationSource(ctx, sourceID, checkpoint.Source.Request)
		}))
		next.Phase = liveMigrationOwnershipCommitted
	case liveMigrationOwnershipCommitted:
		next.Activation, err = flow.Destination.ActivateLiveMigrationDestination(ctx, destinationID, checkpoint.Destination)
		next.Phase = LiveMigrationCompleted
	default:
		return checkpoint, ErrInvalid
	}
	return next, err
}

func (flow LiveMigrationFlow) certify(ctx context.Context, request LiveMigrationRequest,
	checkpoint LiveMigrationCheckpoint,
) (*LiveMigrationCertificates, error) {
	move := request.Preparation.Handoff
	from, err := flow.Source.PrepareLiveMigrationTLS(ctx, move.Previous.Owner.NodeID, checkpoint.Source.Request, false)
	if err != nil {
		return nil, err
	}
	to, err := flow.Destination.PrepareLiveMigrationTLS(ctx, move.Destination.NodeID, checkpoint.Destination, true)
	if err != nil {
		return nil, err
	}
	if !from.ValidFor(checkpoint.Source.Request, false) || !to.ValidFor(checkpoint.Destination, true) {
		return nil, agent.ErrProtocol
	}
	source, destination, err := compute.SignLiveMigrationTLS(from, to)
	if err != nil {
		return nil, err
	}
	return &LiveMigrationCertificates{Source: source, Destination: destination}, nil
}

func (flow LiveMigrationFlow) queueTransfer(ctx context.Context, request LiveMigrationRequest, checkpoint LiveMigrationCheckpoint) error {
	move := request.Preparation.Handoff
	sourceID := move.Previous.Owner.NodeID
	source, destination := checkpoint.peerPlans(request)
	status, err := flow.Source.LiveMigrationPeerStatus(ctx, sourceID, source)
	if err == nil {
		if !status.ValidFor(source) {
			return agent.ErrProtocol
		}
		if status.State == agent.LiveMigrationPeerWaiting || status.State == agent.LiveMigrationPeerAttached {
			return nil
		}
		return flow.confirmQueuedTransfer(ctx, sourceID, checkpoint.Source.Request, ErrLiveMigrationPeerUnconfirmed)
	}
	var failure agent.VMError
	if !errors.As(err, &failure) || failure.Code != "live_migration_peer_unknown" {
		return err
	}
	offer, err := flow.Destination.OfferLiveMigrationPeer(ctx, move.Destination.NodeID, destination)
	if err != nil {
		return flow.confirmQueuedTransfer(ctx, sourceID, checkpoint.Source.Request, err)
	}
	if !offer.ValidFor(source) || !offer.ValidFor(destination) {
		return agent.ErrProtocol
	}
	status, err = flow.Source.ConnectLiveMigrationPeer(ctx, sourceID, agent.LiveMigrationPeerConnection{Plan: source, Offer: offer})
	if err != nil {
		return err
	}
	if !status.ValidFor(source) {
		return agent.ErrProtocol
	}
	if status.State != agent.LiveMigrationPeerWaiting && status.State != agent.LiveMigrationPeerAttached {
		return flow.confirmQueuedTransfer(ctx, sourceID, checkpoint.Source.Request, ErrLiveMigrationPeerUnconfirmed)
	}
	return nil
}

func (flow LiveMigrationFlow) confirmQueuedTransfer(ctx context.Context, sourceID string, source compute.LiveMigrationVMRequest, previous error) error {
	if err := flow.Source.CheckLiveMigrationSourceReady(ctx, sourceID, source); err != nil {
		return errors.Join(previous, err)
	}
	return nil
}
