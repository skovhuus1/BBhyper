package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func TestLiveMigrationFlowResumesDurablePhases(t *testing.T) {
	fixture := newLiveMigrationFlowFixture(t)
	flow := LiveMigrationFlow{Quorum: fixture, Source: fixture, Destination: fixture}
	saveFailed := errors.New("test worker lost checkpoint after host responded")
	var durable LiveMigrationCheckpoint
	var fail string
	var observed []string
	save := func(_ context.Context, next LiveMigrationCheckpoint) error {
		if !next.ValidFor(fixture.request) {
			t.Fatalf("attempted to save an invalid checkpoint in %s", next.Phase)
		}
		if next.Phase == fail {
			fail = ""
			return saveFailed
		}
		// Reopen persisted state on every transition to exercise the stored
		// representation without transferring the admission secret.
		encoded, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), fixture.admission) {
			t.Fatal("transport admission secret reached durable job progress")
		}
		durable = LiveMigrationCheckpoint{}
		if err := json.Unmarshal(encoded, &durable); err != nil {
			t.Fatal(err)
		}
		observed = append(observed, durable.Phase)
		return nil
	}
	run := func(phase string, want error) {
		t.Helper()
		result, err := flow.Run(t.Context(), fixture.request, durable, save)
		if !errors.Is(err, want) || result.Phase != phase || durable.Phase != phase {
			t.Fatalf("wanted %s, %v; returned %s and persisted %s, %v", phase, want, result.Phase, durable.Phase, err)
		}
	}
	fail = liveMigrationTransferQueued
	run(liveMigrationCertified, saveFailed)
	if fixture.phase != liveMigrationReserved || fixture.fenced || fixture.offers != 1 || fixture.connections != 1 {
		t.Fatal("the controller changed ownership or duplicated the connection before cutover")
	}
	run(liveMigrationTransferQueued, cluster.ErrLiveMigrationNotReady)
	if fixture.phase != liveMigrationReserved || fixture.fenced || fixture.offers != 1 || fixture.connections != 1 {
		t.Fatal("retry reopened the direct connection or moved the VM before host readiness")
	}
	fixture.ready = true
	fail = liveMigrationCutover
	run(liveMigrationTransferQueued, saveFailed)
	if fixture.phase != liveMigrationCutover || fixture.continued || fixture.fenced {
		t.Fatal("the controller continued the source before saving the cutover decision")
	}
	fail = liveMigrationOwnershipCommitted
	run(liveMigrationContinued, saveFailed)
	if fixture.phase != liveMigrationOwnershipCommitted || fixture.fences != 1 || fixture.activations != 0 {
		t.Fatal("destination was activated before durable ownership confirmation")
	}
	fail = LiveMigrationCompleted
	run(liveMigrationOwnershipCommitted, saveFailed)
	if fixture.fences != 1 || fixture.activations != 1 {
		t.Fatal("replay fenced the source again or failed to activate the destination")
	}
	run(LiveMigrationCompleted, nil)
	if !durable.Activation.ValidFor(fixture.destination) || durable.DestinationClaim != fixture.claim ||
		fixture.fences != 1 || fixture.activations != 1 {
		t.Fatal("activation replay did not recover the same destination and ownership")
	}
	if strings.Join(observed, ",") != strings.Join(liveMigrationFlowStages[1:], ",") {
		t.Fatalf("unexpected durable order %v", observed)
	}
}

func TestLiveMigrationFlowReconcilesAReplacementAgent(t *testing.T) {
	fixture := newLiveMigrationFlowFixture(t)
	flow := LiveMigrationFlow{Quorum: fixture, Source: fixture, Destination: fixture}
	var durable LiveMigrationCheckpoint
	saveFailure := errors.New("lost result just after connecting the hosts")
	save := func(_ context.Context, next LiveMigrationCheckpoint) error {
		if next.Phase == liveMigrationTransferQueued && !fixture.ready {
			return saveFailure
		}
		durable = next
		return nil
	}
	if _, err := flow.Run(t.Context(), fixture.request, durable, save); !errors.Is(err, saveFailure) {
		t.Fatalf("expected the controller to lose its transport checkpoint: %v", err)
	}
	fixture.forgetPeer = true
	if _, err := flow.Run(t.Context(), fixture.request, durable, save); err == nil || fixture.connections != 1 || fixture.fences != 0 {
		t.Fatal("an unconfirmed connection allowed another source transfer or cutover")
	}
	fixture.ready = true
	if end, err := flow.Run(t.Context(), fixture.request, durable, save); err != nil || end.Phase != LiveMigrationCompleted {
		t.Fatalf("could not reconcile the running migration after loss of agent status: %s, %v", end.Phase, err)
	}
	if fixture.connections != 1 || fixture.fences != 1 || fixture.activations != 1 {
		t.Fatal("agent restart caused a duplicate transfer, fence or activation")
	}
}

type liveMigrationFlowFixture struct {
	t                      *testing.T
	request                LiveMigrationRequest
	source                 compute.LiveMigrationSource
	destination            compute.LiveMigrationVMRequest
	claim                  cluster.Claim
	sender                 compute.LiveMigrationTLSRequest
	receiver               compute.LiveMigrationTLSRequest
	admission              string
	phase                  string
	ready                  bool
	readyError             error
	continued              bool
	fenced                 bool
	forgetPeer             bool
	offers                 int
	connections            int
	fences                 int
	activations            int
	activation             compute.LiveMigrationActivation
	confirmedSourceCancel  int
	confirmedTargetDiscard int
	discardError           error
}

func newLiveMigrationFlowFixture(t *testing.T) *liveMigrationFlowFixture {
	t.Helper()
	move := cluster.Handoff{ID: compute.NewID(), LiveMigration: true,
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: compute.NewID(), ID: compute.NewID()}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()}},
		Destination: cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()}}
	definition := compute.Definition{Version: compute.ClusterVersion, ID: move.Previous.VM.ID, Name: "Migration flow fixture",
		VCPUs: 2, MemoryMiB: 512, DiskGiB: 1, Ownership: move.Previous}
	request := LiveMigrationRequest{Preparation: compute.LiveMigrationPreparation{Handoff: move, DefinitionRevision: definition.Revision()},
		SourceAddress: netip.MustParseAddr("192.0.2.10"), DestinationAddress: netip.MustParseAddr("192.0.2.20")}
	request.Network = compute.LiveMigrationNetwork{
		Source:      compute.LiveMigrationNetworkEndpoint{Address: request.SourceAddress, Interface: "eth1.72", VLAN: 72, MTU: 1450},
		Destination: compute.LiveMigrationNetworkEndpoint{Address: request.DestinationAddress, Interface: "enp4s0.72", VLAN: 72, MTU: 1450},
	}
	sourceVM := compute.LiveMigrationVMRequest{Handoff: move, DefinitionRevision: definition.Revision(), Invocation: strings.Repeat("a", 32)}
	targetVM := sourceVM
	targetVM.Invocation = strings.Repeat("b", 32)
	targetVM.CPU = compute.LiveMigrationCPU{Machine: "pc-q35-10.0", Fingerprint: strings.Repeat("d", 64), TSCFrequency: 2_500_000_000}
	request.CPU = targetVM.CPU
	sender, err := compute.NewLiveMigrationTLSIdentity(sourceVM, false)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := compute.NewLiveMigrationTLSIdentity(targetVM, true)
	if err != nil {
		t.Fatal(err)
	}
	return &liveMigrationFlowFixture{t: t, request: request, source: compute.LiveMigrationSource{Request: sourceVM, Definition: definition, CPU: targetVM.CPU},
		destination: targetVM, sender: sender.Request(), receiver: receiver.Request(),
		claim:     cluster.Claim{VM: move.Previous.VM, Owner: move.Destination, Generation: move.Previous.Generation + 1},
		admission: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("z", 32)))}
}

func (fixture *liveMigrationFlowFixture) ReserveLiveMigration(_ context.Context, move cluster.Handoff) error {
	if move != fixture.request.Preparation.Handoff || (fixture.phase != "" && fixture.phase != liveMigrationReserved) {
		return cluster.ErrOwnershipConflict
	}
	fixture.phase = liveMigrationReserved
	return nil
}

func (fixture *liveMigrationFlowFixture) BeginLiveMigrationCancellation(_ context.Context, move cluster.Handoff) error {
	if move != fixture.request.Preparation.Handoff {
		return cluster.ErrOwnershipConflict
	}
	switch fixture.phase {
	case "":
		fixture.phase = "cancelled"
	case liveMigrationReserved:
		fixture.phase = "cancelling"
	case "cancelling", "cancelled":
	case liveMigrationCutover, liveMigrationOwnershipCommitted:
		return cluster.ErrLiveMigrationCutover
	default:
		return cluster.ErrOwnershipConflict
	}
	return nil
}

func (fixture *liveMigrationFlowFixture) CancelLiveMigration(ctx context.Context, move cluster.Handoff, cancelSource, discardDestination func(context.Context, cluster.Handoff) error) error {
	if move != fixture.request.Preparation.Handoff {
		return cluster.ErrOwnershipConflict
	}
	if fixture.phase == "cancelled" {
		return nil
	}
	if fixture.phase != "cancelling" {
		return cluster.ErrOwnershipConflict
	}
	if err := cancelSource(ctx, move); err != nil {
		return err
	}
	if err := discardDestination(ctx, move); err != nil {
		return err
	}
	fixture.phase = "cancelled"
	return nil
}

func (fixture *liveMigrationFlowFixture) CancelPreparedLiveMigrationSource(_ context.Context, host string, input compute.LiveMigrationPreparation) error {
	if fixture.phase != "cancelling" || input != fixture.request.Preparation || host != input.Handoff.Previous.Owner.NodeID {
		return cluster.ErrOwnershipConflict
	}
	fixture.confirmedSourceCancel++
	return nil
}

func (fixture *liveMigrationFlowFixture) DiscardLiveMigrationDestination(_ context.Context, host string, input compute.LiveMigrationPreparation) error {
	if fixture.phase != "cancelling" || fixture.confirmedSourceCancel == 0 || input != fixture.request.Preparation || host != input.Handoff.Destination.NodeID {
		return cluster.ErrOwnershipConflict
	}
	fixture.confirmedTargetDiscard++
	return fixture.discardError
}

func (fixture *liveMigrationFlowFixture) SealLiveMigrationCutover(ctx context.Context, move cluster.Handoff,
	ready func(context.Context, cluster.Handoff) error,
) error {
	if move != fixture.request.Preparation.Handoff {
		return cluster.ErrOwnershipConflict
	}
	if fixture.phase == liveMigrationCutover {
		return nil
	}
	if fixture.phase != liveMigrationReserved {
		return cluster.ErrOwnershipConflict
	}
	if err := ready(ctx, move); err != nil {
		return err
	}
	fixture.phase = liveMigrationCutover
	return nil
}

func (fixture *liveMigrationFlowFixture) CommitLiveMigration(ctx context.Context, move cluster.Handoff, fencer cluster.Fencer) (cluster.Claim, error) {
	if move != fixture.request.Preparation.Handoff || !fixture.continued {
		return cluster.Claim{}, cluster.ErrOwnershipConflict
	}
	if fixture.phase == liveMigrationOwnershipCommitted {
		return fixture.claim, nil
	}
	if fixture.phase != liveMigrationCutover {
		return cluster.Claim{}, cluster.ErrOwnershipConflict
	}
	proof, err := fencer.Fence(ctx, move)
	if err != nil || proof.Handoff != move || !fixture.fenced {
		return cluster.Claim{}, cluster.ErrFencingUnconfirmed
	}
	fixture.phase = liveMigrationOwnershipCommitted
	return fixture.claim, nil
}

func (fixture *liveMigrationFlowFixture) PrepareLiveMigrationSource(_ context.Context, host string,
	input compute.LiveMigrationPreparation,
) (compute.LiveMigrationSource, error) {
	if fixture.phase != liveMigrationReserved || input != fixture.request.Preparation || host != input.Handoff.Previous.Owner.NodeID {
		return compute.LiveMigrationSource{}, cluster.ErrOwnershipConflict
	}
	return fixture.source, nil
}

func (fixture *liveMigrationFlowFixture) PrepareLiveMigrationDestination(_ context.Context, host string,
	input compute.LiveMigrationTarget,
) (compute.LiveMigrationVMRequest, error) {
	if fixture.phase != liveMigrationReserved || input.Preparation != fixture.request.Preparation ||
		input.Definition != fixture.source.Definition || input.CPU != fixture.source.CPU || host != input.Preparation.Handoff.Destination.NodeID {
		return compute.LiveMigrationVMRequest{}, cluster.ErrOwnershipConflict
	}
	return fixture.destination, nil
}

func (fixture *liveMigrationFlowFixture) PrepareLiveMigrationTLS(_ context.Context, host string,
	input compute.LiveMigrationVMRequest, receiving bool,
) (compute.LiveMigrationTLSRequest, error) {
	if fixture.phase == liveMigrationReserved {
		if receiving && input == fixture.destination && host == input.Handoff.Destination.NodeID {
			return fixture.receiver, nil
		}
		if !receiving && input == fixture.source.Request && host == input.Handoff.Previous.Owner.NodeID {
			return fixture.sender, nil
		}
	}
	return compute.LiveMigrationTLSRequest{}, cluster.ErrOwnershipConflict
}

func (fixture *liveMigrationFlowFixture) OfferLiveMigrationPeer(_ context.Context, host string,
	plan compute.LiveMigrationPeerPlan,
) (compute.LiveMigrationPeerOffer, error) {
	if fixture.forgetPeer {
		return compute.LiveMigrationPeerOffer{}, agent.VMError{Code: "live_migration_not_ready"}
	}
	if fixture.phase != liveMigrationReserved || !plan.Valid() || !plan.Stream.Receiving || plan.Network != fixture.request.Network ||
		plan.Stream.Local != fixture.destination || plan.Stream.Peer != fixture.source.Request || host != plan.Stream.Local.Handoff.Destination.NodeID {
		return compute.LiveMigrationPeerOffer{}, cluster.ErrOwnershipConflict
	}
	fixture.offers++
	return compute.LiveMigrationPeerOffer{Address: netip.AddrPortFrom(plan.Destination, 9423), Binding: plan.Binding(),
		Admission: fixture.admission, ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (fixture *liveMigrationFlowFixture) ConnectLiveMigrationPeer(_ context.Context, host string,
	input agent.LiveMigrationPeerConnection,
) (agent.LiveMigrationPeerStatus, error) {
	plan := input.Plan
	if fixture.offers != 1 || fixture.phase != liveMigrationReserved || !input.Offer.ValidFor(plan) || plan.Stream.Receiving || plan.Network != fixture.request.Network ||
		plan.Stream.Local != fixture.source.Request || plan.Stream.Peer != fixture.destination || host != plan.Stream.Local.Handoff.Previous.Owner.NodeID {
		return agent.LiveMigrationPeerStatus{}, cluster.ErrOwnershipConflict
	}
	fixture.connections++
	return fixture.peerStatus(plan), nil
}

func (fixture *liveMigrationFlowFixture) LiveMigrationPeerStatus(_ context.Context, host string,
	plan compute.LiveMigrationPeerPlan,
) (agent.LiveMigrationPeerStatus, error) {
	if fixture.connections == 0 || fixture.forgetPeer {
		return agent.LiveMigrationPeerStatus{}, agent.VMError{Code: "live_migration_peer_unknown"}
	}
	if host != fixture.source.Request.Handoff.Previous.Owner.NodeID {
		return agent.LiveMigrationPeerStatus{}, cluster.ErrOwnershipConflict
	}
	return fixture.peerStatus(plan), nil
}

func (fixture *liveMigrationFlowFixture) peerStatus(plan compute.LiveMigrationPeerPlan) agent.LiveMigrationPeerStatus {
	data, err := json.Marshal(plan)
	if err != nil {
		fixture.t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return agent.LiveMigrationPeerStatus{Local: plan.Stream.Local, Receiving: plan.Stream.Receiving,
		PlanSHA256: hex.EncodeToString(digest[:]), State: agent.LiveMigrationPeerWaiting}
}

func (fixture *liveMigrationFlowFixture) CheckLiveMigrationSourceReady(_ context.Context, host string, input compute.LiveMigrationVMRequest) error {
	if fixture.phase != liveMigrationReserved || input != fixture.source.Request || host != input.Handoff.Previous.Owner.NodeID {
		return cluster.ErrOwnershipConflict
	}
	if fixture.readyError != nil {
		return fixture.readyError
	}
	if !fixture.ready || fixture.connections != 1 {
		return cluster.ErrLiveMigrationNotReady
	}
	return nil
}

func (fixture *liveMigrationFlowFixture) ContinueLiveMigrationSource(_ context.Context, host string, input compute.LiveMigrationVMRequest) error {
	if fixture.phase != liveMigrationCutover || input != fixture.source.Request || host != input.Handoff.Previous.Owner.NodeID {
		return cluster.ErrOwnershipConflict
	}
	fixture.continued = true
	return nil
}

func (fixture *liveMigrationFlowFixture) FenceLiveMigrationSource(_ context.Context, host string,
	input compute.LiveMigrationVMRequest,
) (cluster.FenceProof, error) {
	if fixture.phase != liveMigrationCutover || !fixture.continued || input != fixture.source.Request || host != input.Handoff.Previous.Owner.NodeID {
		return cluster.FenceProof{}, cluster.ErrOwnershipConflict
	}
	fixture.fences++
	fixture.fenced = true
	return cluster.FenceProof{Handoff: input.Handoff, Evidence: "live-source-retired:" + input.Invocation}, nil
}

func (fixture *liveMigrationFlowFixture) ActivateLiveMigrationDestination(_ context.Context, host string,
	input compute.LiveMigrationVMRequest,
) (compute.LiveMigrationActivation, error) {
	if fixture.phase != liveMigrationOwnershipCommitted || !fixture.fenced || input != fixture.destination || host != input.Handoff.Destination.NodeID {
		return compute.LiveMigrationActivation{}, cluster.ErrOwnershipConflict
	}
	if fixture.activations == 0 {
		fixture.activations++
		fixture.activation = compute.LiveMigrationActivation{HandoffID: input.Handoff.ID, Invocation: input.Invocation,
			Ownership: fixture.claim, Revision: strings.Repeat("c", 64)}
	}
	return fixture.activation, nil
}
