package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func TestLiveMigrationAgentBindsControllerHostAndOperation(t *testing.T) {
	move := cluster.Handoff{
		ID: compute.NewID(), LiveMigration: true,
		Previous: cluster.Claim{
			VM: cluster.VM{ClusterID: compute.NewID(), ID: compute.NewID()}, Generation: 3,
			Owner: cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()},
		},
		Destination: cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()},
	}
	d := compute.Definition{Version: compute.MultipleNetworkAdaptersVersion, ID: move.Previous.VM.ID, Name: "Disposable VM",
		VCPUs: 2, MemoryMiB: 512, DiskGiB: 1, Ownership: move.Previous}
	var adapters []compute.VMNetworkAdapter
	for slot := uint8(1); slot <= 4; slot++ {
		adapter := compute.VMNetworkAdapter{VMPort: network.VMPort{Slot: slot, VLAN: 20, Generation: network.GroupRevision(t.Name())}}
		for i := range adapter.Policy.Rules {
			adapter.Policy.Rules[i] = network.GuestRule{Direction: "out", Action: "allow", Protocol: "tcp",
				Peer: netip.MustParsePrefix("2001:db8:1a2b:3c4d:5e6f:7a8b:9c0d:1234/128"), Port: uint16(8080 + i)}
		}
		adapters = append(adapters, adapter)
	}
	var err error
	d.AdditionalNetworkAdapters, err = compute.NewVMAdditionalNetworkAdapters(adapters)
	if err != nil {
		t.Fatal(err)
	}
	prepare := compute.LiveMigrationPreparation{Handoff: move, DefinitionRevision: d.Revision()}
	source := compute.LiveMigrationVMRequest{Handoff: move, DefinitionRevision: d.Revision(), Invocation: strings.Repeat("a", 32)}
	cpu := compute.LiveMigrationCPU{Machine: "pc-q35-10.0", Fingerprint: strings.Repeat("d", 64), TSCFrequency: 2_500_000_000}
	diskVM := d
	diskVM.ZFSVolume = storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}
	diskPrep := compute.LiveMigrationPreparation{Handoff: move, DefinitionRevision: diskVM.Revision()}
	diskTarget := compute.LiveMigrationDiskTarget{
		Target:   compute.LiveMigrationTarget{Preparation: diskPrep, Definition: diskVM, CPU: cpu},
		PoolGUID: "3", Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny},
	}
	diskReceipt := compute.LiveMigrationDiskReservation{
		Preparation: diskPrep, Source: diskVM.ZFSVolume, Destination: storage.VMVolumeRef{PoolGUID: "3", VolumeGUID: "4"},
		SizeBytes: diskVM.SystemDiskBytes(),
	}
	sourceReceipt := compute.LiveMigrationSource{Request: source, Definition: d, CPU: cpu}
	if body, err := json.Marshal(sourceReceipt); err != nil || len(body) <= 4096 {
		t.Fatalf("source receipt does not exercise the definition response limit: %d bytes, %v", len(body), err)
	}
	destination := source
	destination.Invocation = strings.Repeat("b", 32)
	destination.CPU = cpu
	proof := cluster.FenceProof{Handoff: move, Evidence: "live-source-retired:" + source.Invocation}
	activated := compute.LiveMigrationActivation{
		HandoffID: move.ID, Invocation: destination.Invocation, Revision: strings.Repeat("c", 64),
		Ownership: cluster.Claim{VM: move.Previous.VM, Owner: move.Destination, Generation: move.Previous.Generation + 1},
	}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	var sourceCalls, destinationCalls atomic.Int32
	var inspections, diskInspections, diskCalls, receiverCalls, diskOfferCalls, diskConnectCalls, diskFinalizeCalls, diskFenceCalls atomic.Int32
	acceptSource := func(_ context.Context, input compute.LiveMigrationVMRequest) error {
		if input != source {
			t.Error("source received another operation")
		}
		sourceCalls.Add(1)
		return nil
	}
	ops := &LiveMigrationOperations{
		InspectSource: func(_ context.Context, input compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error) {
			inspections.Add(1)
			if input != prepare {
				return compute.LiveMigrationSource{}, cluster.ErrOwnershipConflict
			}
			return sourceReceipt, nil
		},
		InspectDestination: func(_ context.Context, input compute.LiveMigrationTarget) error {
			if input.Preparation != prepare || input.Definition.Revision() != d.Revision() || input.CPU != cpu {
				t.Error("inspection received a different definition")
			}
			switch inspections.Add(1) {
			case 3:
				return compute.ErrFailoverNetwork
			case 4:
				return compute.ErrLiveMigrationCPUMismatch
			}
			return nil
		},
		InspectDiskDestination: func(_ context.Context, input compute.LiveMigrationDiskTarget) error {
			diskInspections.Add(1)
			if input != diskTarget {
				t.Error("disk inspection received a different placement")
			}
			return nil
		},
		PrepareSource: func(_ context.Context, input compute.LiveMigrationPreparation) (compute.LiveMigrationSource, error) {
			sourceCalls.Add(1)
			if input != prepare {
				return compute.LiveMigrationSource{}, cluster.ErrOwnershipConflict
			}
			return sourceReceipt, nil
		},
		PrepareDestination: func(_ context.Context, input compute.LiveMigrationTarget) (compute.LiveMigrationVMRequest, error) {
			if input.Disk != (compute.LiveMigrationDiskReservation{}) {
				if input.Preparation != diskPrep || input.Definition != diskVM || input.CPU != cpu || input.Disk != diskReceipt {
					return compute.LiveMigrationVMRequest{}, cluster.ErrOwnershipConflict
				}
				receiver := destination
				receiver.DefinitionRevision = diskPrep.DefinitionRevision
				receiver.DestinationDisk = diskReceipt.Destination
				receiverCalls.Add(1)
				return receiver, nil
			}
			if input.Preparation != prepare || input.Definition.Revision() != d.Revision() || input.CPU != cpu {
				t.Error("destination received another definition")
			}
			destinationCalls.Add(1)
			return destination, nil
		},
		ReserveDisk: func(_ context.Context, input compute.LiveMigrationDiskTarget) (compute.LiveMigrationDiskReservation, error) {
			diskCalls.Add(1)
			if input != diskTarget {
				return compute.LiveMigrationDiskReservation{}, storage.ErrVMVolumeCapacity
			}
			return diskReceipt, nil
		},
		OfferDisk: func(_ context.Context, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskOffer, error) {
			diskOfferCalls.Add(1)
			return compute.LiveMigrationDiskOffer{Address: netip.AddrPortFrom(plan.Destination, 12000),
				Binding: plan.Binding()}, nil
		},
		ConnectDisk: func(_ context.Context, request compute.LiveMigrationDiskConnection) (compute.LiveMigrationDiskProgress, error) {
			state := compute.LiveMigrationDiskCopying
			if diskConnectCalls.Add(1) > 1 {
				state = compute.LiveMigrationDiskSynchronized
			}
			return compute.LiveMigrationDiskProgress{Source: request.Plan.Stream.Local, Offer: request.Offer, State: state}, nil
		},
		FinalizeDisk: func(_ context.Context, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationDiskFinalization, error) {
			diskFinalizeCalls.Add(1)
			return compute.LiveMigrationDiskFinalization{Destination: plan.Stream.Local, Binding: plan.Binding()}, nil
		},
		PrepareTLS: func(_ context.Context, input compute.LiveMigrationVMRequest, receiving bool) (compute.LiveMigrationTLSRequest, error) {
			if receiving {
				if input != destination {
					return compute.LiveMigrationTLSRequest{}, cluster.ErrOwnershipConflict
				}
				destinationCalls.Add(1)
			} else {
				if input != source {
					return compute.LiveMigrationTLSRequest{}, cluster.ErrOwnershipConflict
				}
				sourceCalls.Add(1)
			}
			identity, err := compute.NewLiveMigrationTLSIdentity(input, receiving)
			if err != nil {
				return compute.LiveMigrationTLSRequest{}, err
			}
			return identity.Request(), nil
		},
		CheckSourceReady: acceptSource,
		ContinueSource:   acceptSource,
		FenceSource: func(ctx context.Context, input compute.LiveMigrationVMRequest) (cluster.FenceProof, error) {
			return proof, acceptSource(ctx, input)
		},
		FenceDiskSource: func(_ context.Context, input compute.LiveMigrationDiskFence) (cluster.FenceProof, error) {
			diskFenceCalls.Add(1)
			return cluster.FenceProof{Handoff: input.Plan.Stream.Local.Handoff,
				Evidence: "live-source-retired:" + input.Plan.Stream.Local.Invocation}, nil
		},
		CancelSource: acceptSource,
		CancelPreparedSource: func(_ context.Context, input compute.LiveMigrationPreparation) error {
			if input != prepare {
				return cluster.ErrOwnershipConflict
			}
			return nil
		},
		DiscardDestination: func(_ context.Context, input compute.LiveMigrationPreparation) error {
			if input != prepare {
				t.Error("destination discarded another operation")
			}
			destinationCalls.Add(1)
			return nil
		},
		ActivateDestination: func(_ context.Context, _ compute.LiveMigrationVMRequest) (compute.LiveMigrationActivation, error) {
			destinationCalls.Add(1)
			return activated, nil
		},
	}
	registration := compute.VMOwnershipRegistration{Claim: move.Previous, Revision: prepare.DefinitionRevision}
	registration.Claim.Generation = 1
	var protects atomic.Int32
	node := func(id string, native *LiveMigrationOperations) http.Handler {
		t.Helper()
		operations := NativeOperations{LiveMigration: native}
		if native != nil {
			operations.ProtectVMOwnership = func(_ context.Context, input compute.VMOwnershipRegistration) error {
				if input != registration {
					t.Error("the agent received a different registration")
				}
				protects.Add(1)
				return nil
			}
		}
		handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, operations)
		if err != nil {
			t.Fatal(err)
		}
		return handler
	}
	peers := newMigrationPeerTestFixture(t)
	check := compute.LiveMigrationNetworkCheck{Preparation: prepare, Network: compute.LiveMigrationNetwork{
		Source:      compute.LiveMigrationNetworkEndpoint{Address: netip.MustParseAddr("192.0.2.10"), Interface: "net.72", VLAN: 72, MTU: 1450},
		Destination: compute.LiveMigrationNetworkEndpoint{Address: netip.MustParseAddr("192.0.2.20"), Interface: "eth1.72", VLAN: 72, MTU: 1450},
	}}
	networkOffer := compute.LiveMigrationPeerOffer{Address: netip.AddrPortFrom(check.Network.Destination.Address, 12345), Binding: check.Binding(),
		Admission: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{22}, 32)), ExpiresAt: time.Now().Add(10 * time.Second)}
	peers.destination.listenProbe = func(_ context.Context, request compute.LiveMigrationNetworkCheck) (migrationNetworkProbe, error) {
		if request != check {
			t.Error("destination received another migration network")
		}
		return testMigrationNetworkProbe{networkOffer}, nil
	}
	peers.source.checkProbe = func(_ context.Context, request compute.LiveMigrationNetworkCheck, offer compute.LiveMigrationPeerOffer) error {
		if request != check || !request.ValidOffer(offer) {
			t.Error("source received another migration network or offer")
		}
		if offer.Admission != networkOffer.Admission {
			return compute.ErrLiveMigrationNetworkDown
		}
		return nil
	}
	sourceOperations, destinationOperations := *ops, *ops
	sourceOperations.Peers = peers.source
	destinationOperations.Peers = peers.destination
	sourceHandler := node(move.Previous.Owner.NodeID, &sourceOperations)
	sourceServer, sourceTrust, sourceCert := startTestAgent(t, sourceHandler)
	sourceClient, err := NewClient(sourceServer.URL, token, sourceTrust, sourceCert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sourceClient.Close)
	destServer, destTrust, destCert := startTestAgentTLS(t, node(move.Destination.NodeID, &destinationOperations), true)
	destClient, err := NewClient(destServer.URL, token, destTrust, destCert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(destClient.Close)

	ctx := t.Context()
	path := liveMigrationPath + move.ID + "/source-ready"
	assertRejected := func(client *Client, agentID, path string, input compute.LiveMigrationVMRequest, code string) {
		t.Helper()
		var failure VMError
		var response compute.LiveMigrationVMRequest
		err := client.jsonOperation(ctx, agentID, path, input, &response)
		if !errors.As(err, &failure) || failure.Code != code {
			t.Fatalf("want %s, got %v", code, err)
		}
	}
	anonymous, err := NewClient(sourceServer.URL, token, sourceTrust, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(anonymous.Close)
	if err := anonymous.CheckLiveMigrationSourceReady(ctx, move.Previous.Owner.NodeID, source); err == nil {
		t.Fatal("mTLS accepted a requester without a controller certificate")
	}
	wrongToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{28}, 32))
	withoutToken, err := NewClient(destServer.URL, wrongToken, destTrust, destCert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(withoutToken.Close)
	if err := anonymous.ProtectVMOwnership(ctx, move.Previous.Owner.NodeID, registration); err == nil {
		t.Fatal("VM ownership protection accepted a token without mTLS")
	}
	var rejectedRegistration VMError
	var registrationReply compute.VMOwnershipRegistration
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, ownershipRegistrationPath+registration.Claim.VM.ID,
		registration, &registrationReply); !errors.As(err, &rejectedRegistration) || rejectedRegistration.Code != "invalid_vm_ownership_registration" {
		t.Fatalf("the destination could protect a claim for a different node: %v", err)
	}
	if err := sourceClient.ProtectVMOwnership(ctx, move.Previous.Owner.NodeID, registration); err != nil || protects.Load() != 1 {
		t.Fatalf("the source did not return the exact protected claim: %v, %d", err, protects.Load())
	}
	var unauthorized *HTTPError
	if err := withoutToken.DiscardLiveMigrationDestination(ctx, move.Destination.NodeID, prepare); !errors.As(err, &unauthorized) ||
		unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("the right certificate bypassed the agent token: %v", err)
	}
	request := httptest.NewRequest(http.MethodPut, path, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	sourceHandler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("agent handler accepted a token alone: HTTP %d", recorder.Code)
	}
	noRuntime := httptest.NewRecorder()
	node(move.Previous.Owner.NodeID, nil).ServeHTTP(noRuntime, request)
	if noRuntime.Code != http.StatusNotFound {
		t.Fatalf("a non-compute handler exposed a migration action: HTTP %d", noRuntime.Code)
	}
	assertRejected(destClient, move.Previous.Owner.NodeID, path, source, "host_identity")
	assertRejected(destClient, move.Destination.NodeID, path, source, "invalid_live_migration")
	assertRejected(sourceClient, move.Previous.Owner.NodeID, liveMigrationPath+compute.NewID()+"/source-ready", source, "invalid_live_migration")
	incomplete := source
	incomplete.Invocation = strings.Repeat("0", 32)
	assertRejected(sourceClient, move.Previous.Owner.NodeID, path, incomplete, "invalid_live_migration")
	assertRejected(destClient, move.Destination.NodeID, liveMigrationPath+move.ID+"/source-tls", source, "invalid_live_migration")
	assertRejected(sourceClient, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/destination-tls", destination, "invalid_live_migration")
	assertRejected(sourceClient, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/source-tls", destination, "live_migration_ownership_conflict")
	var otherSource compute.LiveMigrationSource
	var rejected VMError
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, liveMigrationPath+move.ID+"/prepare-source", prepare, &otherSource); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("destination accepted a request for the source definition: %v", err)
	}
	if sourceCalls.Load() != 0 || destinationCalls.Load() != 0 {
		t.Fatal("an unauthorised or mismatched request reached the compute engine")
	}
	diskPath := liveMigrationPath + move.ID + "/reserve-disk"
	var unexpectedDisk compute.LiveMigrationDiskReservation
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, diskPath, diskTarget, &unexpectedDisk); !errors.As(err, &rejected) ||
		rejected.Code != "invalid_live_migration" {
		t.Fatalf("the source could reserve the destination disk: %v", err)
	}
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, liveMigrationPath+compute.NewID()+"/reserve-disk", diskTarget, &unexpectedDisk); !errors.As(err, &rejected) ||
		rejected.Code != "invalid_live_migration" {
		t.Fatalf("the destination could reserve another job's disk: %v", err)
	}
	if _, err := withoutToken.ReserveLiveMigrationDestinationDisk(ctx, move.Destination.NodeID, diskTarget); !errors.As(err, &unauthorized) ||
		unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("a requester without the token could reserve the destination disk: %v", err)
	}
	if diskCalls.Load() != 0 {
		t.Fatal("an unauthorised disk reservation reached compute")
	}
	if receipt, err := destClient.ReserveLiveMigrationDestinationDisk(ctx, move.Destination.NodeID, diskTarget); err != nil || receipt != diskReceipt {
		t.Fatalf("unexpected destination disk receipt: %+v, %v", receipt, err)
	}
	receiver := diskTarget.Target
	receiver.Disk = diskReceipt
	if prepared, err := destClient.PrepareLiveMigrationDestination(ctx, move.Destination.NodeID, receiver); err != nil ||
		prepared.DestinationDisk != diskReceipt.Destination || prepared.DefinitionRevision != diskPrep.DefinitionRevision {
		t.Fatalf("the destination did not bind the armed receiver to the reserved disk: %+v, %v", prepared, err)
	}
	receiver.Disk.Destination.PoolGUID = diskReceipt.Source.PoolGUID
	if _, err := destClient.PrepareLiveMigrationDestination(ctx, move.Destination.NodeID, receiver); !errors.Is(err, ErrProtocol) ||
		receiverCalls.Load() != 1 {
		t.Fatalf("an invalid target disk reached the receiver: %v, %d", err, receiverCalls.Load())
	}
	outOfSpace := diskTarget
	outOfSpace.PoolGUID = "5"
	if _, err := destClient.ReserveLiveMigrationDestinationDisk(ctx, move.Destination.NodeID, outOfSpace); !errors.As(err, &rejected) ||
		rejected.Code != "vm_disk_capacity" {
		t.Fatalf("the destination did not report insufficient capacity: %v", err)
	}
	diskSource, diskDestination := source, destination
	diskSource.DefinitionRevision = diskPrep.DefinitionRevision
	diskDestination.DefinitionRevision, diskDestination.DestinationDisk = diskPrep.DefinitionRevision, diskReceipt.Destination
	diskPlan := compute.LiveMigrationPeerPlan{
		Source: check.Network.Source.Address, Destination: check.Network.Destination.Address, Network: check.Network,
		Stream: compute.LiveMigrationStream{Local: diskDestination, Peer: diskSource, Receiving: true,
			TLS: compute.LiveMigrationTLSCertificate{Authority: []byte{1}, Certificate: []byte{2}}, PeerCertificate: []byte{3}},
	}
	var invalidDiskOffer compute.LiveMigrationDiskOffer
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/offer-disk",
		diskPlan, &invalidDiskOffer); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("source could offer the destination disk: %v", err)
	}
	if _, err := withoutToken.OfferLiveMigrationDisk(ctx, move.Destination.NodeID, diskPlan); !errors.As(err, &unauthorized) ||
		unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("a requester without the token could offer the disk: %v", err)
	}
	withoutNetwork := diskPlan
	withoutNetwork.Network = compute.LiveMigrationNetwork{}
	if _, err := destClient.OfferLiveMigrationDisk(ctx, move.Destination.NodeID, withoutNetwork); !errors.Is(err, ErrProtocol) ||
		diskOfferCalls.Load() != 0 {
		t.Fatalf("an invalid disk offer reached the destination: %v, %d", err, diskOfferCalls.Load())
	}
	diskOffer, err := destClient.OfferLiveMigrationDisk(ctx, move.Destination.NodeID, diskPlan)
	if err != nil || !diskOffer.ValidFor(diskPlan) || diskOfferCalls.Load() != 1 {
		t.Fatalf("invalid disk offer receipt: %+v, %v", diskOffer, err)
	}
	outgoingDiskPlan := diskPlan
	outgoingDiskPlan.Stream.Local, outgoingDiskPlan.Stream.Peer = diskSource, diskDestination
	outgoingDiskPlan.Stream.TLS.Certificate, outgoingDiskPlan.Stream.PeerCertificate =
		diskPlan.Stream.PeerCertificate, diskPlan.Stream.TLS.Certificate
	outgoingDiskPlan.Stream.Receiving = false
	diskConnection := compute.LiveMigrationDiskConnection{Plan: outgoingDiskPlan, Offer: diskOffer}
	var invalidCopy compute.LiveMigrationDiskProgress
	diskConnectPath := liveMigrationPath + move.ID + "/connect-disk"
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, diskConnectPath, diskConnection,
		&invalidCopy); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("destination could connect as disk source: %v", err)
	}
	if _, err := anonymous.ConnectLiveMigrationDisk(ctx, move.Previous.Owner.NodeID, diskConnection); err == nil {
		t.Fatal("an unauthenticated controller could start the disk copy")
	}
	foreignOffer := diskConnection
	foreignOffer.Offer.Binding = strings.Repeat("a", 64)
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, diskConnectPath, foreignOffer,
		&invalidCopy); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" || diskConnectCalls.Load() != 0 {
		t.Fatalf("source accepted a foreign disk offer: %v, %d", err, diskConnectCalls.Load())
	}
	for _, state := range []string{compute.LiveMigrationDiskCopying, compute.LiveMigrationDiskSynchronized} {
		if progress, err := sourceClient.ConnectLiveMigrationDisk(ctx, move.Previous.Owner.NodeID, diskConnection); err != nil ||
			!progress.ValidFor(diskConnection) || progress.State != state {
			t.Fatalf("source did not confirm disk copy state %s: %+v, %v", state, progress, err)
		}
	}
	var invalidFinalization compute.LiveMigrationDiskFinalization
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/finalize-disk",
		diskPlan, &invalidFinalization); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" || diskFinalizeCalls.Load() != 0 {
		t.Fatalf("the source could finalize the receiving disk: %v, %d", err, diskFinalizeCalls.Load())
	}
	if _, err := destClient.FinalizeLiveMigrationDisk(ctx, move.Destination.NodeID, diskPlan); err == nil || diskFinalizeCalls.Load() != 1 {
		t.Fatalf("the receiver accepted an unsigned disk confirmation: %v, %d", err, diskFinalizeCalls.Load())
	}
	diskFence := compute.LiveMigrationDiskFence{Plan: outgoingDiskPlan, Proof: compute.LiveMigrationDiskFinalization{
		Destination: diskDestination, Binding: diskOffer.Binding,
	}}
	if _, err := sourceClient.FenceLiveMigrationSourceWithDisk(ctx, move.Previous.Owner.NodeID, diskFence); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a missing disk signature reached the source: %v", err)
	}
	diskFence.Proof.Signature = []byte{4} // The native compute test verifies real signatures.
	var forbiddenFence cluster.FenceProof
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, liveMigrationPath+move.ID+"/fence-disk-source",
		diskFence, &forbiddenFence); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" || diskFenceCalls.Load() != 0 {
		t.Fatalf("the destination could retire the source: %v, %d", err, diskFenceCalls.Load())
	}
	diskOperation := move
	diskOperation.ID = compute.NewID()
	diskFence.Plan.Stream.Local.Handoff, diskFence.Plan.Stream.Peer.Handoff = diskOperation, diskOperation
	diskFence.Proof.Destination, diskFence.Proof.Binding = diskFence.Plan.Stream.Peer, diskFence.Plan.Binding()
	if result, err := sourceClient.FenceLiveMigrationSourceWithDisk(ctx, move.Previous.Owner.NodeID, diskFence); err != nil ||
		result.Handoff != diskOperation || result.Evidence != proof.Evidence || diskFenceCalls.Load() != 1 {
		t.Fatalf("the source did not return its retirement evidence: %+v, %v", result, err)
	}
	if _, err := anonymous.InspectLiveMigrationSource(ctx, move.Previous.Owner.NodeID, prepare); err == nil {
		t.Fatal("an unauthenticated caller inspected the source definition")
	}
	if err := destClient.jsonOperation(ctx, move.Destination.NodeID, liveMigrationPath+move.ID+"/inspect-source",
		prepare, &otherSource); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("the destination could answer for the source: %v", err)
	}
	if result, err := sourceClient.InspectLiveMigrationSource(ctx, move.Previous.Owner.NodeID, prepare); err != nil || result != sourceReceipt {
		t.Fatalf("source inspection: %+v, %v", result.Request, err)
	}
	inspection := compute.LiveMigrationTarget{Preparation: prepare, Definition: d, CPU: cpu}
	if err := destClient.InspectLiveMigrationDestination(ctx, move.Destination.NodeID, inspection); err != nil {
		t.Fatalf("destination inspection: %v", err)
	}
	if err := destClient.InspectLiveMigrationDestination(ctx, move.Destination.NodeID, inspection); !errors.As(err, &rejected) || rejected.Code != "inspection_guest_network_unavailable" {
		t.Fatalf("destination did not report an invalid port group: %v", err)
	}
	if err := destClient.InspectLiveMigrationDestination(ctx, move.Destination.NodeID, inspection); !errors.As(err, &rejected) || rejected.Code != "live_migration_cpu_mismatch" {
		t.Fatalf("destination did not report an incompatible CPU: %v", err)
	}
	if inspections.Load() != 4 || sourceCalls.Load() != 0 || destinationCalls.Load() != 0 {
		t.Fatal("inspection reached a preparation or power callback")
	}
	reservationsBeforeInspection := diskCalls.Load()
	if err := destClient.InspectLiveMigrationDiskDestination(ctx, move.Destination.NodeID, diskTarget); err != nil {
		t.Fatalf("destination disk inspection: %v", err)
	}
	var wrongRoleInspection migrationInspectionReceipt
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/inspect-disk-destination",
		diskTarget, &wrongRoleInspection); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("source could inspect a destination disk: %v", err)
	}
	if diskInspections.Load() != 1 || diskCalls.Load() != reservationsBeforeInspection {
		t.Fatal("disk inspection reached a reservation or accepted the source role")
	}
	var wrongRoleOffer compute.LiveMigrationPeerOffer
	if err := sourceClient.jsonOperation(ctx, move.Previous.Owner.NodeID, liveMigrationPath+move.ID+"/network-offer", check, &wrongRoleOffer); !errors.As(err, &rejected) || rejected.Code != "invalid_live_migration" {
		t.Fatalf("source could listen for the destination: %v", err)
	}
	offer, err := destClient.OfferLiveMigrationNetwork(ctx, move.Destination.NodeID, check)
	if err != nil || !check.ValidOffer(offer) {
		t.Fatalf("destination did not offer the configured migration network: %v", err)
	}
	if err := anonymous.CheckLiveMigrationNetwork(ctx, move.Previous.Owner.NodeID, check, offer); err == nil {
		t.Fatal("an unauthenticated controller could check the dedicated connection")
	}
	if err := sourceClient.CheckLiveMigrationNetwork(ctx, move.Previous.Owner.NodeID, check, offer); err != nil {
		t.Fatalf("source could not check the accepted destination offer: %v", err)
	}
	changedOffer := offer
	changedOffer.Admission = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	if err := sourceClient.CheckLiveMigrationNetwork(ctx, move.Previous.Owner.NodeID, check, changedOffer); !errors.As(err, &rejected) || rejected.Code != "live_migration_network_unreachable" {
		t.Fatalf("source did not report an unconfirmed migration connection: %v", err)
	}
	if result, err := sourceClient.PrepareLiveMigrationSource(ctx, move.Previous.Owner.NodeID, prepare); err != nil || result != sourceReceipt {
		t.Fatalf("prepare source returned another definition or invocation: %+v, %v", result.Request, err)
	}
	otherRevision := prepare
	otherRevision.DefinitionRevision = strings.Repeat("d", 64)
	if _, err := sourceClient.PrepareLiveMigrationSource(ctx, move.Previous.Owner.NodeID, otherRevision); !errors.As(err, &rejected) || rejected.Code != "live_migration_ownership_conflict" {
		t.Fatalf("source accepted another definition revision: %v", err)
	}

	got, err := destClient.PrepareLiveMigrationDestination(ctx, move.Destination.NodeID,
		inspection)
	if err != nil || got != destination {
		t.Fatalf("prepare destination: %+v, %v", got, err)
	}
	sourceTLS, err := sourceClient.PrepareLiveMigrationTLS(ctx, move.Previous.Owner.NodeID, source, false)
	if err != nil || !sourceTLS.ValidFor(source, false) {
		t.Fatalf("source TLS: %v", err)
	}
	targetTLS, err := destClient.PrepareLiveMigrationTLS(ctx, move.Destination.NodeID, destination, true)
	if err != nil || !targetTLS.ValidFor(destination, true) {
		t.Fatalf("destination TLS: %v", err)
	}
	sourcePlan, destinationPlan := testLiveMigrationPeerAPI(t, peers, sourceClient, destClient, anonymous, sourceTLS, targetTLS)
	if err := sourceClient.CheckLiveMigrationSourceReady(ctx, move.Previous.Owner.NodeID, source); err != nil {
		t.Fatal(err)
	}
	if err := sourceClient.ContinueLiveMigrationSource(ctx, move.Previous.Owner.NodeID, source); err != nil {
		t.Fatal(err)
	}
	if result, err := sourceClient.FenceLiveMigrationSource(ctx, move.Previous.Owner.NodeID, source); err != nil || result != proof {
		t.Fatalf("retire source: %+v, %v", result, err)
	}
	assertMigrationPeerState(t, sourceClient, move.Previous.Owner.NodeID, sourcePlan, LiveMigrationPeerClosed)
	if result, err := destClient.ActivateLiveMigrationDestination(ctx, move.Destination.NodeID, destination); err != nil || result != activated {
		t.Fatalf("activate destination: %+v, %v", result, err)
	}
	assertMigrationPeerState(t, destClient, move.Destination.NodeID, destinationPlan, LiveMigrationPeerClosed)
	if _, err := destClient.ActivateLiveMigrationDestination(ctx, move.Destination.NodeID, source); err == nil {
		t.Fatal("accepted a receipt for a different invocation")
	}
	if err := sourceClient.CancelLiveMigrationSource(ctx, move.Previous.Owner.NodeID, source); err != nil {
		t.Fatal(err)
	}
	if err := sourceClient.CancelPreparedLiveMigrationSource(ctx, move.Previous.Owner.NodeID, prepare); err != nil {
		t.Fatalf("source could not use its own recorded preparation for cancellation: %v", err)
	}
	if err := destClient.DiscardLiveMigrationDestination(ctx, move.Destination.NodeID, prepare); err != nil {
		t.Fatal(err)
	}
	if sourceCalls.Load() != 7 || destinationCalls.Load() != 5 {
		t.Fatalf("unexpected compute calls: %d source, %d destination", sourceCalls.Load(), destinationCalls.Load())
	}

	fabricated := activated
	fabricated.Ownership.Generation++
	unconfirmed, trust, cert := startTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(fabricated)
	}))
	client, err := NewClient(unconfirmed.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if result, err := client.ActivateLiveMigrationDestination(ctx, move.Destination.NodeID, destination); !errors.Is(err, ErrProtocol) ||
		result != (compute.LiveMigrationActivation{}) {
		t.Fatalf("the client accepted a receipt with another generation: %+v, %v", result, err)
	}
}

type testMigrationNetworkProbe struct {
	offer compute.LiveMigrationPeerOffer
}

func (probe testMigrationNetworkProbe) Offer() compute.LiveMigrationPeerOffer { return probe.offer }
func (testMigrationNetworkProbe) Wait(context.Context) error                  { return nil }
