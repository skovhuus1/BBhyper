//go:build linux

package cluster

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeLiveMigrationQuorumAuthority(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires three disposable etcd voters")
	}
	trust, identity, options, caDER, observerIdentity, signingKey := ownershipTestCertificatesWithSigner(t)
	defer clear(signingKey)
	store, _, _, _, administrator, _ := startOwnershipTestCluster(t, binary, trust, identity, options, caDER, observerIdentity)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	scope := LiveMigrationQuorumScope{ClusterID: fixtureID(1)}
	foreign := LiveMigrationQuorumScope{ClusterID: fixtureID(3)}
	source := NodeBoot{NodeID: fixtureID(23), BootID: fixtureID(24)}
	destination := NodeBoot{NodeID: fixtureID(25), BootID: fixtureID(26)}
	vm := VM{ClusterID: scope.ClusterID, ID: fixtureID(22)}
	otherVM := VM{ClusterID: foreign.ClusterID, ID: vm.ID}
	claim, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	otherClaim, err := store.Bootstrap(ctx, otherVM, source)
	if err != nil {
		t.Fatal(err)
	}
	operation := Handoff{ID: fixtureID(27), Previous: claim, Destination: destination, LiveMigration: true}

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	csr, key, err := NewLiveMigrationQuorumRequest(scope)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	if _, err := SignLiveMigrationQuorumRequest(foreign, csr, ca, signingKey); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("signed an identity for another BBHyper cluster: %v", err)
	}
	certificate, err := SignLiveMigrationQuorumRequest(scope, csr, ca, signingKey)
	if err != nil {
		t.Fatal(err)
	}
	writer := administrator
	writer.ClientCert, err = tls.X509KeyPair(certificate, key)
	if err != nil {
		t.Fatal(err)
	}
	rejectOpen := func(config OwnershipConnection, expected error) {
		t.Helper()
		if _, closeClient, err := OpenLiveMigrationAuthority(ctx, scope, config); !errors.Is(err, expected) {
			if closeClient != nil {
				_ = closeClient()
			}
			t.Fatalf("opened an invalid authority or got the wrong error: %v", err)
		}
	}
	rejectOpen(writer, ErrLiveMigrationAuthority)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("granted access on an etcd cluster without authorization: %v", err)
	}
	adminClient, err := newQuorumClient(administrator)
	if err != nil {
		t.Fatal(err)
	}
	defer adminClient.Close()
	enableMembershipAuthorization(t, adminClient)
	rejectOpen(administrator, ErrLiveMigrationAuthority)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatal(err)
	}
	presencePrefix := hostPresencePrefix + scope.ClusterID + "/"
	if _, err := adminClient.RoleRevokePermission(ctx, scope.Principal(), presencePrefix, clientv3.GetPrefixRangeEnd(presencePrefix)); err != nil {
		t.Fatal(err)
	}
	rejectOpen(writer, rpctypes.ErrPermissionDenied)
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatalf("adding heartbeat read access to an existing role failed: %v", err)
	}
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
		t.Fatalf("grant replay: %v", err)
	}
	wrongCluster := writer
	wrongCluster.ClusterID ^= 1 << 63
	rejectOpen(wrongCluster, ErrConsensusIdentity)

	authority, closeAuthority, err := OpenLiveMigrationAuthority(ctx, scope, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAuthority()
	t.Run("planned restart transfers only a drained VM to the confirmed new boot", func(t *testing.T) {
		old := NodeBoot{NodeID: fixtureID(550), BootID: fixtureID(551)}
		next := NodeBoot{NodeID: old.NodeID, BootID: fixtureID(552)}
		vm := VM{ClusterID: scope.ClusterID, ID: fixtureID(553)}
		previous, err := store.Bootstrap(ctx, vm, old)
		if err != nil {
			t.Fatal(err)
		}
		plan := PlannedVMRestart{Handoff: Handoff{ID: fixtureID(554), Previous: previous, Destination: next},
			Revision: strings.Repeat("c", 64)}
		if _, err := authority.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
			t.Fatalf("committed without a new heartbeat: %v", err)
		}
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, next)
		pending := Handoff{ID: fixtureID(555), Previous: previous, Destination: destination, LiveMigration: true}
		setPending := func(move *Handoff) {
			data, err := json.Marshal(Ownership{Claim: previous, Pending: move})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := adminClient.Put(ctx, vm.key(), string(data)); err != nil {
				t.Fatal(err)
			}
		}
		setPending(&pending)
		if _, err := authority.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrOwnershipInHandoff) {
			t.Fatalf("replaced a reserved migration: %v", err)
		}
		setPending(nil)
		policy := HAProtection{VM: vm, OperationID: fixtureID(556), Generation: 1, Plan: &HAPlan{
			Source: previous, DefinitionRevision: plan.Revision, Volume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"},
			DiskBytes: 1 << 30, Destinations: []string{destination.NodeID},
		}}
		data, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		policyKey := haProtectionKey(vm)
		prefix := haProtectionPrefix + scope.ClusterID + "/"
		if _, err := adminClient.RoleRevokePermission(ctx, scope.Principal(), prefix, clientv3.GetPrefixRangeEnd(prefix)); err != nil {
			t.Fatal(err)
		}
		if _, err := authority.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrPlannedVMRestartAccess) {
			t.Fatalf("the old role could transfer ownership without reading HA protection: %v", err)
		}
		if err := GrantLiveMigrationQuorum(ctx, scope, administrator); err != nil {
			t.Fatalf("could not update the existing quorum role: %v", err)
		}
		if _, err := authority.store.kv.Put(ctx, policyKey, string(data)); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("the authority could edit HA protection: %v", err)
		}
		if _, err := adminClient.Put(ctx, policyKey, string(data)); err != nil {
			t.Fatal(err)
		}
		if _, err := authority.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrPlannedVMRestartHA) {
			t.Fatalf("bypassed active HA protection: %v", err)
		}
		if _, err := adminClient.Delete(ctx, policyKey); err != nil {
			t.Fatal(err)
		}
		changing := &plannedRestartCommitKV{KV: authority.store.kv, before: func() {
			publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, next)
		}}
		changed := &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(changing, writer.ClusterID)}
		if _, err := changed.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
			t.Fatalf("a replaced heartbeat lease authorized the handoff: %v", err)
		}
		if err := store.Authorize(ctx, previous); err != nil {
			t.Fatalf("a denied transfer changed the previous claim: %v", err)
		}
		changing.before = func() {
			if _, err := adminClient.Put(ctx, policyKey, string(data)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := changed.CommitPlannedVMRestart(ctx, plan); err == nil {
			t.Fatal("a policy change during the transaction did not block the handoff")
		}
		if _, err := adminClient.Delete(ctx, policyKey); err != nil {
			t.Fatal(err)
		}
		disconnected := &registrationReplyLostKV{KV: authority.store.kv}
		interrupted := &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(disconnected, writer.ClusterID)}
		if _, err := interrupted.CommitPlannedVMRestart(ctx, plan); !errors.Is(err, ErrConsensusUnavailable) || !disconnected.lost {
			t.Fatalf("the lost quorum write reply was not ambiguous: %v", err)
		}
		got, err := authority.CommitPlannedVMRestart(ctx, plan)
		if err != nil || got != plan.Claim() {
			t.Fatalf("planned restart did not commit exactly one owner generation: %+v, %v", got, err)
		}
		replayed, err := authority.CommitPlannedVMRestart(ctx, plan)
		if err != nil || replayed != got {
			t.Fatalf("retry changed the committed owner: %+v, %v", replayed, err)
		}
		changedRevision := plan
		changedRevision.Revision = strings.Repeat("d", 64)
		if _, err := authority.CommitPlannedVMRestart(ctx, changedRevision); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("a different revision reused the completed plan: %v", err)
		}
		if err := store.Authorize(ctx, previous); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the previous boot retained write authority: %v", err)
		}
		if err := store.Authorize(ctx, got); err != nil {
			t.Fatalf("the planned successor could not use ownership: %v", err)
		}
	})
	t.Run("planned restarts preserve the approved HA staging and failover", func(t *testing.T) {
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		old := NodeBoot{NodeID: fixtureID(560), BootID: fixtureID(561)}
		standby := NodeBoot{NodeID: fixtureID(570), BootID: fixtureID(571)}
		vm := VM{ClusterID: scope.ClusterID, ID: fixtureID(562)}
		previous, err := store.Bootstrap(ctx, vm, old)
		check(err)
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, old)
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, standby)
		original := HAPlan{Source: previous, DefinitionRevision: strings.Repeat("a", 64),
			Volume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}, DiskBytes: 1 << 30,
			Destinations: []string{standby.NodeID}, Automatic: true, Resources: HAResources{VCPUs: 2, MemoryMiB: 512}}
		policy, err := store.changeHAProtection(ctx, HAProtectionChange{
			VM: vm, OperationID: fixtureID(563), Plan: &original,
		})
		check(err)
		lease, err := adminClient.Grant(ctx, 600)
		check(err)
		ready := HAReadiness{VM: vm, Destination: standby, ApprovalID: policy.OperationID, DefinitionRevision: original.DefinitionRevision}
		check(store.recordHAReadiness(ctx, ready, lease.ID))

		plan := PlannedVMRestart{Handoff: Handoff{ID: fixtureID(564), Previous: previous,
			Destination: NodeBoot{NodeID: old.NodeID, BootID: fixtureID(565)}},
			Revision: original.DefinitionRevision, NextRevision: strings.Repeat("b", 64)}
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, plan.Handoff.Destination)
		wrong := plan
		wrong.Revision = strings.Repeat("f", 64)
		if _, err := authority.CommitPlannedVMRestart(ctx, wrong); !errors.Is(err, ErrPlannedVMRestartHA) {
			t.Fatalf("the active approval was reused for different hardware: %v", err)
		}
		claim, err := authority.CommitPlannedVMRestart(ctx, plan)
		check(err)
		if claim != plan.Claim() {
			t.Fatalf("unexpected restart claim: %+v", claim)
		}
		wrong = plan
		wrong.NextRevision = strings.Repeat("f", 64)
		if _, err := authority.CommitPlannedVMRestart(ctx, wrong); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the restart receipt was reused for a different successor definition: %v", err)
		}

		plan = PlannedVMRestart{Handoff: Handoff{ID: fixtureID(566), Previous: claim,
			Destination: NodeBoot{NodeID: old.NodeID, BootID: fixtureID(567)}},
			Revision: plan.NextRevision, NextRevision: strings.Repeat("c", 64)}
		sourceLease := publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, plan.Handoff.Destination)
		claim, err = authority.CommitPlannedVMRestart(ctx, plan)
		check(err)
		replayed, err := authority.CommitPlannedVMRestart(ctx, plan)
		check(err)
		if claim != plan.Claim() || replayed != claim {
			t.Fatalf("restart retry created a different ownership generation: %+v, %+v", claim, replayed)
		}
		raw, _, err := store.readHAProtection(ctx, vm, haProtectionKey(vm))
		check(err)
		if !raw.matches(policy) {
			t.Fatalf("management modified the original approval: %+v", raw)
		}
		effective, _, err := store.readEffectiveHAProtection(ctx, vm)
		check(err)
		want := original
		want.Source, want.DefinitionRevision = claim, plan.NextRevision
		if effective.Plan == nil || effective.Plan.Staging == nil ||
			*effective.Plan.Staging != (HAStagingAnchor{Source: previous, Revision: original.DefinitionRevision}) ||
			!effective.matches(HAProtection{VM: vm, Generation: policy.Generation, OperationID: policy.OperationID, Plan: &want}) {
			t.Fatalf("the original authorization or staged definition was lost: %+v", effective.Plan)
		}
		forged := HAProtectionChange{VM: vm, OperationID: fixtureID(568), ExpectedGeneration: policy.Generation, Plan: effective.Plan}
		if _, err := store.changeHAProtection(ctx, forged); !errors.Is(err, ErrHAProtectionInvalid) {
			t.Fatalf("an operator could publish an arbitrary staging anchor: %v", err)
		}
		if err := store.recordHAReadiness(ctx, ready, lease.ID); !errors.Is(err, ErrHAProtectionConflict) {
			t.Fatalf("stale readiness was renewed: %v", err)
		}
		_, err = adminClient.Revoke(ctx, sourceLease)
		check(err)
		placement, _, err := store.chooseHAPlacement(ctx, vm, true)
		check(err)
		if placement.Destination != nil {
			t.Fatal("an old readiness lease became eligible after the source restart")
		}
		ready.DefinitionRevision = plan.NextRevision
		check(store.recordHAReadiness(ctx, ready, lease.ID))
		move := Handoff{ID: fixtureID(569), Previous: claim, Destination: standby, HAApproval: policy.OperationID,
			HAPlacement: true, HAAutomatic: true}
		check(store.reserveHAHandoff(ctx, move))
		fenced := false
		fencer := testFencer(func(_ context.Context, requested Handoff) (FenceProof, error) {
			fenced = requested == move
			return FenceProof{Handoff: requested, Evidence: "native-fixture-fence"}, nil
		})
		taken, err := store.Transfer(ctx, move, fencer)
		check(err)
		if !fenced || taken != move.nextClaim() {
			t.Fatalf("the resumed policy did not fence the latest source boot: %+v", taken)
		}
		snapshot, err := store.observeHADestination(ctx, vm.ClusterID, standby.NodeID)
		check(err)
		found := false
		for _, activation := range snapshot.PendingActivations {
			found = found || (activation.Handoff == move && activation.DefinitionRevision == plan.NextRevision && activation.DestinationPresent)
		}
		if !found {
			t.Fatal("the target could not resume activation for the transferred definition")
		}
		check(store.confirmHAStart(ctx, move, nil))
		if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the fenced source retained ownership: %v", err)
		}
	})
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, foreign.ClusterID, nil); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("quorum accepted a host that does not own the VM: %v", err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, []string{source.NodeID}); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the source appeared as its own destination: %v", err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, nil); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("quorum reported a source with no heartbeat: %v", err)
	}
	otherOperation := operation
	otherOperation.Previous = otherClaim
	if err := authority.ReserveLiveMigration(ctx, otherOperation); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the authority accepted a VM in another cluster: %v", err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("a new migration accepted an unconfirmed source boot: %v", err)
	}
	sourceLease := publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, source)
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationTargetBootUnconfirmed) {
		t.Fatalf("a new migration accepted an unconfirmed destination boot: %v", err)
	}
	replacement := destination
	replacement.BootID = fixtureID(28)
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	unregistered := VM{ClusterID: scope.ClusterID, ID: fixtureID(515)}
	registration := InitialOwnershipRegistration{ID: fixtureID(516), Revision: strings.Repeat("a", 64)}
	expected := Claim{VM: unregistered, Owner: source, Generation: 1}
	confirm := func(received Claim) error {
		if received != expected {
			t.Fatalf("the host received a different initial claim: %+v", received)
		}
		return nil
	}
	lost := errors.New("host protection reply lost")
	if _, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, registration, func(received Claim) error {
		_ = confirm(received)
		return lost
	}); !errors.Is(err, lost) {
		t.Fatalf("lost host reply did not stop registration: %v", err)
	}
	if _, err := authority.VMOwner(ctx, unregistered.ID); !errors.Is(err, ErrOwnershipMissing) {
		t.Fatalf("quorum published an owner before confirmation: %v", err)
	}
	disconnected := &registrationReplyLostKV{KV: authority.store.kv}
	interrupted := &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(disconnected, writer.ClusterID)}
	if _, err := interrupted.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, registration, confirm); !errors.Is(err, ErrConsensusUnavailable) || !disconnected.lost {
		t.Fatalf("the simulated lost response was not ambiguous: %v", err)
	}
	if _, err := adminClient.Revoke(ctx, sourceLease); err != nil {
		t.Fatal(err)
	}
	unexpectedWrite := func(Claim) error {
		t.Fatal("recovery attempted to change the protected VM definition")
		return nil
	}
	replayed, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, source.NodeID, registration, unexpectedWrite)
	if err != nil || replayed != expected {
		t.Fatalf("could not recover an exact registration with no active heartbeat: %+v, %v", replayed, err)
	}
	reboot := NodeBoot{NodeID: source.NodeID, BootID: fixtureID(517)}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, reboot)
	replayed, err = authority.RegisterInitialVMOwner(ctx, unregistered.ID, reboot.NodeID, registration, unexpectedWrite)
	if err != nil || replayed != expected {
		t.Fatalf("reboot changed the recovered registration: %+v, %v", replayed, err)
	}
	restarted := expected
	restarted.Owner = reboot
	if err := store.Authorize(ctx, restarted); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the restarted boot could use the old ownership: %v", err)
	}
	for _, invalid := range []struct {
		nodeID  string
		receipt InitialOwnershipRegistration
	}{
		{destination.NodeID, registration},
		{source.NodeID, InitialOwnershipRegistration{ID: fixtureID(518), Revision: registration.Revision}},
		{source.NodeID, InitialOwnershipRegistration{ID: registration.ID, Revision: strings.Repeat("b", 64)}},
	} {
		if _, err := authority.RegisterInitialVMOwner(ctx, unregistered.ID, invalid.nodeID, invalid.receipt, unexpectedWrite); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("another host, job or revision reused the registered claim: %v", err)
		}
	}
	uncommitted := VM{ClusterID: scope.ClusterID, ID: fixtureID(521)}
	retryRegistration := InitialOwnershipRegistration{ID: fixtureID(522), Revision: registration.Revision}
	nextBoot := NodeBoot{NodeID: source.NodeID, BootID: fixtureID(523)}
	if _, err := authority.RegisterInitialVMOwner(ctx, uncommitted.ID, source.NodeID, retryRegistration, func(claim Claim) error {
		if claim.Owner != reboot {
			t.Fatalf("the wrong boot was chosen before the heartbeat changed: %+v", claim)
		}
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, nextBoot)
		return nil
	}); !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("quorum published a registration after the host rebooted before commit: %v", err)
	}
	replayed, err = authority.RegisterInitialVMOwner(ctx, uncommitted.ID, source.NodeID, retryRegistration, func(claim Claim) error {
		if claim.Owner != nextBoot {
			t.Fatalf("the current boot was not used for uncommitted registration: %+v", claim)
		}
		return nil
	})
	if err != nil || replayed.Owner != nextBoot {
		t.Fatalf("the uncommitted job did not register the new host boot on retry: %+v, %v", replayed, err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, source)
	persisted, err := authority.VMOwner(ctx, unregistered.ID)
	if err != nil || persisted.Claim != expected || persisted.Registration == nil || *persisted.Registration != registration {
		t.Fatalf("quorum did not retain the exact job receipt: %+v, %v", persisted, err)
	}
	legacy := VM{ClusterID: scope.ClusterID, ID: fixtureID(519)}
	legacyClaim, err := store.Bootstrap(ctx, legacy, source)
	if err != nil {
		t.Fatal(err)
	}
	legacyRegistration := InitialOwnershipRegistration{ID: fixtureID(520), Revision: registration.Revision}
	replayed, err = authority.RegisterInitialVMOwner(ctx, legacy.ID, source.NodeID, legacyRegistration, func(claim Claim) error {
		if claim != legacyClaim {
			t.Fatalf("registration changed an existing legacy claim: %+v", claim)
		}
		return nil
	})
	if err != nil || replayed != legacyClaim {
		t.Fatalf("could not confirm a legacy claim with the same boot: %+v, %v", replayed, err)
	}
	foreignNode := NodeBoot{NodeID: fixtureID(506), BootID: fixtureID(507)}
	publishTestLiveMigrationPresence(t, ctx, adminClient, foreign.ClusterID, foreignNode)
	var candidates []string
	for i := 600; i < 669; i++ {
		candidates = append(candidates, fixtureID(i))
	}
	candidates = append(candidates, foreignNode.NodeID, destination.NodeID)
	reader := &migrationSnapshotKV{KV: authority.store.kv, after: func() {
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, replacement)
	}}
	snapshot := &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(reader, writer.ClusterID)}
	hostView, err := snapshot.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, candidates)
	if err != nil || reader.reads != 3 || hostView.Source != claim || len(hostView.Destinations) != 1 ||
		hostView.Destinations[destination.NodeID] != destination {
		t.Fatalf("wrong host observations across batches: %+v, %v", hostView, err)
	}
	maintenance, err := authority.ObserveMaintenanceReserve(ctx, []string{source.NodeID, replacement.NodeID, foreignNode.NodeID})
	if err != nil || maintenance.Plan != nil || maintenance.Report != nil || len(maintenance.Hosts) != 2 ||
		maintenance.Hosts[source.NodeID].Boot != source || maintenance.Hosts[replacement.NodeID].Boot != replacement {
		t.Fatalf("maintenance observation omitted live boots or included a foreign host: %+v, %v", maintenance, err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); !errors.Is(err, ErrLiveMigrationTargetBootUnconfirmed) {
		t.Fatalf("a new migration accepted a different destination boot: %v", err)
	}
	destinationLease := publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	state, err := authority.store.readLiveMigration(ctx, operation)
	if err != nil || state.ownership.Claim != claim || state.ownership.Pending != nil || state.recordRevision != 0 {
		t.Fatalf("an unconfirmed host changed VM ownership: %+v, %v", state, err)
	}
	checks, err := authority.store.compareLiveMigrationHosts(ctx, operation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adminClient.Revoke(ctx, destinationLease); err != nil {
		t.Fatal(err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	state.ownership.Pending = &operation
	if err := authority.store.writeLiveMigration(ctx, state, operation, liveMigrationReserved, checks...); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a newer lease reused an old read in the reservation transaction: %v", err)
	}
	if err := authority.ReserveLiveMigration(ctx, operation); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.ObserveLiveMigrationHosts(ctx, vm.ID, source.NodeID, candidates); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("quorum offered destinations while a handoff was reserved: %v", err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, replacement)
	if err := authority.ReserveLiveMigration(ctx, operation); err != nil {
		t.Fatalf("a stored reservation could not be retrieved after losing the original destination lease: %v", err)
	}
	publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, destination)
	if err := authority.SealLiveMigrationCutover(ctx, operation, func(_ context.Context, handoff Handoff) error {
		if handoff != operation {
			t.Fatal("cutover ran for another operation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	retired := testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		return FenceProof{Handoff: handoff, Evidence: "live-source-retired:abcde0123456789fabcde0123456789f"}, nil
	})
	owner, err := authority.CommitLiveMigration(ctx, operation, retired)
	if err != nil || owner != operation.nextClaim() {
		t.Fatalf("committed owner = %+v, %v", owner, err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the former owner remained authorized: %v", err)
	}
	if err := store.Authorize(ctx, owner); err != nil {
		t.Fatalf("the new owner was not authorized: %v", err)
	}

	writerClient, err := newQuorumClient(writer)
	if err != nil {
		t.Fatal(err)
	}
	defer writerClient.Close()
	for _, key := range []string{otherVM.key(), haProtectionKey(otherVM), liveMigrationPrefix + foreign.ClusterID + "/test",
		hostPresenceKey(foreign.ClusterID, destination.NodeID), "/bbhyper/v1/unrelated/test"} {
		if _, err := writerClient.Get(ctx, key); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can read outside its scope at %s: %v", key, err)
		}
		if _, err := writerClient.Put(ctx, key, "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			t.Fatalf("writer can write outside its scope at %s: %v", key, err)
		}
	}
	presenceKey := hostPresenceKey(scope.ClusterID, source.NodeID)
	if _, err := writerClient.Get(ctx, presenceKey); err != nil {
		t.Fatalf("writer cannot observe its own cluster's host heartbeat: %v", err)
	}
	if _, err := writerClient.Put(ctx, presenceKey, "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("writer can impersonate a host heartbeat: %v", err)
	}
	if _, err := writerClient.AuthStatus(ctx); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("writer can use an administrative API: %v", err)
	}
	observer := administrator
	observer.ClientCert = observerIdentity
	observerClient, err := newQuorumClient(observer)
	if err != nil {
		t.Fatal(err)
	}
	defer observerClient.Close()
	if _, err := observerClient.Get(ctx, vm.key()); err != nil {
		t.Fatalf("observer cannot read ownership: %v", err)
	}
	if _, err := observerClient.Put(ctx, vm.key(), "invalid"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("observer can modify ownership: %v", err)
	}
	t.Run("placement pause stops new arrivals and allows evacuation", func(t *testing.T) {
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		leaving := NodeBoot{NodeID: fixtureID(760), BootID: fixtureID(761)}
		target := NodeBoot{NodeID: fixtureID(762), BootID: fixtureID(763)}
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, leaving)
		publishTestLiveMigrationPresence(t, ctx, adminClient, scope.ClusterID, target)
		active := VM{ClusterID: scope.ClusterID, ID: fixtureID(764)}
		claim, err := store.Bootstrap(ctx, active, leaving)
		check(err)
		move := Handoff{ID: fixtureID(765), Previous: claim, Destination: target, LiveMigration: true}

		_, err = authority.ChangeHostPlacement(ctx, leaving.NodeID, HostPlacementChange{ID: fixtureID(766), Paused: true})
		check(err)
		pause := HostPlacementChange{ID: fixtureID(767), Paused: true}
		current, err := authority.ChangeHostPlacement(ctx, target.NodeID, pause)
		check(err)
		replayed, err := authority.ChangeHostPlacement(ctx, target.NodeID, pause)
		check(err)
		if !current.Paused || current.Revision != pause.ID || replayed != current {
			t.Fatalf("the pause could not be replayed: %+v, %+v", current, replayed)
		}
		observation, err := authority.ObserveLiveMigrationHosts(ctx, active.ID, leaving.NodeID, []string{target.NodeID})
		check(err)
		if observation.Source != claim || len(observation.Destinations) != 0 || !observation.PausedDestinations[target.NodeID] {
			t.Fatalf("the paused host appeared as a new target or blocked outbound review: %+v", observation)
		}
		if err := authority.ReserveLiveMigration(ctx, move); !errors.Is(err, ErrHostPlacementPaused) {
			t.Fatalf("a new arrival bypassed the pause: %v", err)
		}
		registration := InitialOwnershipRegistration{ID: fixtureID(768), Revision: strings.Repeat("a", 64)}
		if _, err := authority.RegisterInitialVMOwner(ctx, fixtureID(769), target.NodeID, registration, func(Claim) error {
			t.Fatal("a paused host received a new clustered VM definition")
			return nil
		}); !errors.Is(err, ErrHostPlacementPaused) {
			t.Fatalf("new ownership bypassed the pause: %v", err)
		}
		_, err = authority.ChangeHostPlacement(ctx, target.NodeID, HostPlacementChange{ID: fixtureID(770), Revision: current.Revision})
		check(err)
		if _, err := authority.ChangeHostPlacement(ctx, target.NodeID, pause); !errors.Is(err, ErrHostPlacementChanged) {
			t.Fatalf("an old request overwrote a newer setting: %v", err)
		}
		check(authority.ReserveLiveMigration(ctx, move))
		_, err = authority.ChangeHostPlacement(ctx, target.NodeID, HostPlacementChange{ID: fixtureID(771), Revision: fixtureID(770), Paused: true})
		check(err)
		check(authority.ReserveLiveMigration(ctx, move))
	})
	if _, err := adminClient.RoleGrantPermission(ctx, scope.Principal(), otherVM.key(), "", clientv3.PermissionType(clientv3.PermRead)); err != nil {
		t.Fatal(err)
	}
	if err := GrantLiveMigrationQuorum(ctx, scope, administrator); !errors.Is(err, ErrLiveMigrationAuthority) {
		t.Fatalf("provisioning accepted an existing role with excess privileges: %v", err)
	}
}

type plannedRestartCommitKV struct {
	clientv3.KV
	before func()
}

func (kv *plannedRestartCommitKV) Txn(ctx context.Context) clientv3.Txn {
	kv.before()
	return kv.KV.Txn(ctx)
}

type migrationSnapshotKV struct {
	clientv3.KV
	reads int
	after func()
}

type registrationReplyLostKV struct {
	clientv3.KV
	lost bool
}

func (kv *registrationReplyLostKV) Get(ctx context.Context, key string, opts ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	if kv.lost {
		return nil, context.DeadlineExceeded
	}
	return kv.KV.Get(ctx, key, opts...)
}

func (kv *registrationReplyLostKV) Txn(ctx context.Context) clientv3.Txn {
	return &registrationReplyLostTxn{Txn: kv.KV.Txn(ctx), kv: kv}
}

type registrationReplyLostTxn struct {
	clientv3.Txn
	kv *registrationReplyLostKV
}

func (txn *registrationReplyLostTxn) If(checks ...clientv3.Cmp) clientv3.Txn {
	txn.Txn = txn.Txn.If(checks...)
	return txn
}

func (txn *registrationReplyLostTxn) Then(operations ...clientv3.Op) clientv3.Txn {
	txn.Txn = txn.Txn.Then(operations...)
	return txn
}

func (txn *registrationReplyLostTxn) Commit() (*clientv3.TxnResponse, error) {
	result, err := txn.Txn.Commit()
	if err == nil && result.Succeeded {
		txn.kv.lost = true
		return nil, context.DeadlineExceeded
	}
	return result, err
}

func (kv *migrationSnapshotKV) Txn(ctx context.Context) clientv3.Txn {
	kv.reads++
	txn := kv.KV.Txn(ctx)
	if kv.reads != 2 {
		return txn
	}
	return migrationSnapshotTxn{Txn: txn, after: kv.after}
}

type migrationSnapshotTxn struct {
	clientv3.Txn
	after func()
}

func (txn migrationSnapshotTxn) Then(operations ...clientv3.Op) clientv3.Txn {
	txn.Txn = txn.Txn.Then(operations...)
	return txn
}

func (txn migrationSnapshotTxn) Commit() (*clientv3.TxnResponse, error) {
	result, err := txn.Txn.Commit()
	if err == nil {
		txn.after()
	}
	return result, err
}
