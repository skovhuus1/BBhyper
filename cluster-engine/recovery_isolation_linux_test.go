//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testNativeQuorumIsolation(t *testing.T, ctx context.Context, store *OwnershipStore, hold QuorumRecoveryHold, former Claim) (RecoveryActivation, RecoveryWriterInventory, func(context.Context, []RecoveryWriter) error) {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	first := RecoveryWriter{NodeID: former.Owner.NodeID, SystemUUID: fixtureID(540)}
	second := RecoveryWriter{NodeID: fixtureID(541), SystemUUID: fixtureID(542)}
	inspector := NodeBoot{NodeID: fixtureID(543), BootID: fixtureID(544)}
	inventory := RecoveryWriterInventory{
		Version: 1, ClusterID: hold.ClusterID, ArchiveSHA256: hold.ArchiveSHA256, SourceEtcd: hold.SourceEtcd, TargetEtcd: hold.TargetEtcd,
		StorageIsolationReference: "independent fabric change 2043", RetiredWriters: []RecoveryWriter{second, first},
	}
	var requests, mutations atomic.Int64
	var secondPoweredOff atomic.Bool
	var secondRestoreAlwaysOff atomic.Bool
	secondRestoreAlwaysOff.Store(true)
	previousReplacement := RecoveryWriter{NodeID: inspector.NodeID, SystemUUID: fixtureID(555)}
	var replacementPoweredOff atomic.Bool
	for _, writer := range []RecoveryWriter{first, second, previousReplacement} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.Method != http.MethodGet {
				mutations.Add(1)
				http.Error(w, "read-only facility account", http.StatusMethodNotAllowed)
				return
			}
			user, secret, ok := r.BasicAuth()
			if !ok || user != "observer" || secret != "test-only" || r.URL.Path != "/redfish/v1/Systems/writer" {
				http.Error(w, "invalid target or credentials", http.StatusUnauthorized)
				return
			}
			power, policy := "Off", "AlwaysOff"
			if writer == second && !secondPoweredOff.Load() || writer == previousReplacement && !replacementPoweredOff.Load() {
				power = "On"
			}
			if writer == second && !secondRestoreAlwaysOff.Load() {
				policy = "LastState"
			}
			_ = json.NewEncoder(w).Encode(redfishSystem{
				Path: r.URL.Path, UUID: writer.SystemUUID, SystemType: "Physical", PowerState: power, PowerRestorePolicy: policy,
			})
		}))
		t.Cleanup(server.Close)
		writeQuorumFixture(t, filepath.Join(directory, writer.NodeID+".json"), quorumFixtureJSON(t, redfishTarget{
			ClusterID: hold.ClusterID, Origin: server.URL, SystemPath: "/redfish/v1/Systems/writer",
			SystemUUID: writer.SystemUUID, Username: "observer",
		}))
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
		writeQuorumFixture(t, filepath.Join(directory, writer.NodeID+"-ca.pem"), cert)
		writeQuorumFixture(t, filepath.Join(directory, writer.NodeID+"-password"), []byte("test-only\n"))
	}
	verify := func(ctx context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(ctx, directory, hold.ClusterID, writers)
	}
	operation := fixtureID(545)
	missing := inventory
	missing.RetiredWriters = []RecoveryWriter{second}
	if _, err := store.attestQuorumIsolation(ctx, missing, inspector, operation, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) || requests.Load() != 0 {
		t.Fatalf("omitting the archived writer reached hardware verification: %v, requests=%d", err, requests.Load())
	}
	if _, err := store.attestQuorumIsolation(ctx, inventory, inspector, operation, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) || !strings.Contains(err.Error(), "is On") {
		t.Fatalf("accepted an independently listed but powered-on writer: %v", err)
	}
	secondPoweredOff.Store(true)
	secondRestoreAlwaysOff.Store(false)
	if _, err := store.attestQuorumIsolation(ctx, inventory, inspector, operation, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("accepted a writer without a permanent power-off policy: %v", err)
	}
	secondRestoreAlwaysOff.Store(true)
	mismatch := inventory
	mismatch.RetiredWriters = []RecoveryWriter{first, {NodeID: second.NodeID, SystemUUID: fixtureID(546)}}
	if _, err := store.attestQuorumIsolation(ctx, mismatch, inspector, operation, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) || !strings.Contains(err.Error(), "physical system UUID changed") {
		t.Fatalf("accepted a different physical writer: %v", err)
	}

	receipt, err := store.attestQuorumIsolation(ctx, inventory, inspector, operation, verify)
	if err != nil || receipt.OperationID != operation || receipt.Inspector != inspector ||
		receipt.Inventory.ArchiveSHA256 != hold.ArchiveSHA256 || len(receipt.Inventory.RetiredWriters) != 2 ||
		!receipt.ExpiresAt.Equal(receipt.VerifiedAt.Add(recoveryIsolationValidity)) {
		t.Fatalf("attest complete inventory: %+v, %v", receipt, err)
	}
	replayed, err := store.attestQuorumIsolation(ctx, inventory, inspector, operation, verify)
	if err != nil || !replayed.ExpiresAt.Equal(receipt.ExpiresAt) || replayed.InventorySHA256 != receipt.InventorySHA256 {
		t.Fatalf("replayed receipt changed its original deadline: %+v, %v", replayed, err)
	}
	expired := receipt
	expired.VerifiedAt = time.Now().UTC().Add(-10 * time.Minute)
	expired.ExpiresAt = expired.VerifiedAt.Add(recoveryIsolationValidity)
	key := recoveryIsolationPrefix + inventory.ClusterID + "/" + operation
	if _, err := store.kv.Put(ctx, key, string(quorumFixtureJSON(t, expired))); err != nil {
		t.Fatal(err)
	}
	if _, err := store.attestQuorumIsolation(ctx, inventory, inspector, operation, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("the same operation revived its expired evidence: %v", err)
	}
	if err := store.Authorize(ctx, former); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("the isolation check implicitly authorized the old writer: %v", err)
	}
	request := RecoveryActivationRequest{
		Previous: former, Destination: inspector, ReceiptID: operation,
		VMArchiveSHA256: strings.Repeat("a", 64),
		Disk:            RecoveryDisk{LocalDiskIdentity: strings.Repeat("b", 64)},
	}
	if _, err := store.recoverWriter(ctx, request, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("an expired receipt activated a writer: %v", err)
	}
	request.ReceiptID = fixtureID(547)
	if _, err := store.attestQuorumIsolation(ctx, inventory, inspector, request.ReceiptID, verify); err != nil {
		t.Fatal(err)
	}
	preview, err := store.recoverWriter(ctx, request, false, nil)
	if err != nil || preview.Claim != request.Claim() {
		t.Fatalf("preview rejected a valid writer: %+v, %v", preview, err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, request.Claim()); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("preview changed write ownership: %v", err)
	}
	wrongBoot := request
	wrongBoot.Destination.BootID = fixtureID(548)
	if _, err := store.recoverWriter(ctx, wrongBoot, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("accepted a receipt from a different destination boot: %v", err)
	}
	secondPoweredOff.Store(false)
	if _, err := store.recoverWriter(ctx, request, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) || !strings.Contains(err.Error(), "is On") {
		t.Fatalf("granted ownership after a retired writer powered on: %v", err)
	}
	secondPoweredOff.Store(true)
	activated, err := store.recoverWriter(ctx, request, true, verify)
	if err != nil || !activated.equal(preview) {
		t.Fatalf("activate recovered writer: %+v, %v", activated, err)
	}
	if current, err := store.authorizeRecoveredWriter(ctx, request.Claim()); err != nil || !current.equal(activated) {
		t.Fatalf("recovered ownership is unavailable: %+v, %v", current, err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, wrongBoot.Claim()); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("different boot can use recovered ownership: %v", err)
	}
	if err := store.Authorize(ctx, former); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("releasing one VM cleared the ordinary cluster hold: %v", err)
	}
	rejectReplay := func(context.Context, []RecoveryWriter) error {
		return errors.New("committed recovery must not depend on repeating Redfish")
	}
	if current, err := store.recoverWriter(ctx, request, true, rejectReplay); err != nil || !current.equal(activated) {
		t.Fatalf("exact committed recovery is not resumable: %+v, %v", current, err)
	}
	swappedDisk := request
	swappedDisk.Disk.LocalDiskIdentity = strings.Repeat("c", 64)
	if _, err := store.recoverWriter(ctx, swappedDisk, true, verify); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("accepted a different system disk for an already activated writer: %v", err)
	}
	if mutations.Load() != 0 || requests.Load() < 8 {
		t.Fatalf("unexpected observations or attempted Redfish mutations: observed=%d changes=%d", requests.Load(), mutations.Load())
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_PRIOR_WRITERS_ATTESTED_OK")
	t.Log("BBHYPER_QUORUM_RECOVERY_WRITER_ACTIVATED_OK")
	resumed := testNativeRecoveryRestart(t, ctx, store, activated, inventory, verify)
	takenOver := testNativeRecoveryTakeover(t, ctx, store, resumed, inventory, previousReplacement, &replacementPoweredOff, verify)
	if mutations.Load() != 0 {
		t.Fatalf("recovery attempted %d Redfish mutations", mutations.Load())
	}
	inventory.RetiredWriters = append(inventory.RetiredWriters, previousReplacement)
	return takenOver, inventory, verify
}

func testNativeRecoveryRestart(t *testing.T, ctx context.Context, store *OwnershipStore, activated RecoveryActivation,
	inventory RecoveryWriterInventory, verify func(context.Context, []RecoveryWriter) error) RecoveryActivation {
	t.Helper()
	old := activated.Claim
	prepare := RecoveryRestartRequest{Expected: old, Node: old.Owner, Operation: fixtureID(550),
		DefinitionSHA256: strings.Repeat("d", 64), Disk: activated.Disk}
	resume := prepare
	resume.Node.BootID = fixtureID(551)
	resume.IsolationReceipt = activated.ReceiptID
	check := func(phase RecoveryRestartPhase, request RecoveryRestartRequest, want error) RecoveryActivation {
		t.Helper()
		writer, err := store.recoverRestart(ctx, phase, request, true, verify)
		if !errors.Is(err, want) {
			t.Fatalf("restart %s, expected %v, got %+v: %v", phase, want, writer, err)
		}
		return writer
	}
	check(RecoveryRestartResume, resume, ErrRecoveryRestartUnconfirmed)
	if preview, err := store.recoverRestart(ctx, RecoveryRestartPrepare, prepare, false, nil); err != nil || preview.RestartHold.ID != prepare.Operation {
		t.Fatalf("restart preparation preview: %+v, %v", preview, err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, old); err != nil {
		t.Fatalf("preview changed the old boot's authorization: %v", err)
	}
	held := check(RecoveryRestartPrepare, prepare, nil)
	incompatible := held
	incompatible.Version = 1
	if held.Version != 2 || incompatible.valid(old.VM, QuorumRecoveryHold{
		Version: 1, Complete: true, ClusterID: inventory.ClusterID, ArchiveSHA256: inventory.ArchiveSHA256,
		SourceEtcd: inventory.SourceEtcd, TargetEtcd: inventory.TargetEtcd,
	}) {
		t.Fatal("a version 1 reader could ignore the restart hold")
	}
	if retry := check(RecoveryRestartPrepare, prepare, nil); !retry.equal(held) {
		t.Fatal("preparing again changed the restart hold")
	}
	if _, err := store.authorizeRecoveredWriter(ctx, old); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("a held boot still has write authorization: %v", err)
	}
	wrongCancel := prepare
	wrongCancel.Node = resume.Node
	check(RecoveryRestartCancel, wrongCancel, ErrRecoveryRestartUnconfirmed)
	cancelled := check(RecoveryRestartCancel, prepare, nil)
	if retry := check(RecoveryRestartCancel, prepare, nil); !retry.equal(cancelled) {
		t.Fatal("replaying cancellation changed the writer")
	}
	check(RecoveryRestartPrepare, prepare, ErrRecoveryRestartUnconfirmed)
	if _, err := store.authorizeRecoveredWriter(ctx, old); err != nil {
		t.Fatalf("cancelling failed to restore the original boot's authorization: %v", err)
	}
	prepare.Operation = fixtureID(552)
	resume.Operation = prepare.Operation
	check(RecoveryRestartPrepare, prepare, nil)
	check(RecoveryRestartResume, resume, ErrQuorumRecoveryIsolation)
	resume.IsolationReceipt = fixtureID(553)
	if _, err := store.attestQuorumIsolation(ctx, inventory, resume.Node, resume.IsolationReceipt, verify); err != nil {
		t.Fatal(err)
	}
	wrongConfig := resume
	wrongConfig.DefinitionSHA256 = strings.Repeat("e", 64)
	check(RecoveryRestartResume, wrongConfig, ErrRecoveryRestartUnconfirmed)
	wrongDisk := resume
	wrongDisk.Disk.LocalDiskIdentity = strings.Repeat("f", 64)
	check(RecoveryRestartResume, wrongDisk, ErrRecoveryDiskUnconfirmed)
	wrongNode := resume
	wrongNode.Node.NodeID = fixtureID(554)
	check(RecoveryRestartResume, wrongNode, ErrRecoveryRestartUnconfirmed)
	resumed := check(RecoveryRestartResume, resume, nil)
	if resumed.Claim != (Claim{VM: old.VM, Owner: resume.Node, Generation: old.Generation + 1}) || resumed.LastRestart.From != old {
		t.Fatalf("new boot did not receive the next generation: %+v", resumed)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, old); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the old boot regained write authorization after resume: %v", err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, resumed.Claim); err != nil {
		t.Fatalf("the new boot cannot authorize the original disk: %v", err)
	}
	for _, claim := range []Claim{old, resumed.Claim} {
		resume.Expected = claim
		if retried, err := store.recoverRestart(ctx, RecoveryRestartResume, resume, true, func(context.Context, []RecoveryWriter) error {
			return errors.New("committed restart repeated physical checks")
		}); err != nil || !retried.equal(resumed) {
			t.Fatalf("cannot replay committed restart with local claim %v: %+v, %v", claim, retried, err)
		}
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_WRITER_RESTARTED_OK")
	return resumed
}

func testNativeRecoveryTakeover(t *testing.T, ctx context.Context, store *OwnershipStore, current RecoveryActivation,
	inventory RecoveryWriterInventory, source RecoveryWriter, poweredOff *atomic.Bool,
	verify func(context.Context, []RecoveryWriter) error) RecoveryActivation {
	t.Helper()
	destination := NodeBoot{NodeID: fixtureID(560), BootID: fixtureID(561)}
	old := current.Claim
	request := RecoveryActivationRequest{Previous: old, Destination: destination, ReceiptID: fixtureID(562),
		VMArchiveSHA256: strings.Repeat("2", 64), Disk: current.Disk}
	if _, err := store.attestQuorumIsolation(ctx, inventory, destination, request.ReceiptID, verify); err != nil {
		t.Fatal(err)
	}
	if _, err := store.recoverWriter(ctx, request, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("an unscoped receipt authorized takeover: %v", err)
	}
	request.ReceiptID = fixtureID(563)
	inventory.TakeoverVM = old.VM.ID
	if _, err := store.attestQuorumIsolation(ctx, inventory, destination, request.ReceiptID, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) ||
		!strings.Contains(err.Error(), "current writer") {
		t.Fatalf("the takeover could omit its current writer: %v", err)
	}
	inventory.RetiredWriters = append(inventory.RetiredWriters, source)
	if _, err := store.attestQuorumIsolation(ctx, inventory, destination, request.ReceiptID, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) ||
		!strings.Contains(err.Error(), "is On") {
		t.Fatalf("the takeover accepted an online current writer: %v", err)
	}
	poweredOff.Store(true)
	receipt, err := store.attestQuorumIsolation(ctx, inventory, destination, request.ReceiptID, verify)
	if err != nil || receipt.Target.Claim != old || receipt.Target.Revision <= 0 {
		t.Fatalf("attest the current writer and original inventory: %+v, %v", receipt, err)
	}
	if _, err := store.recoverWriter(ctx, request, false, nil); err != nil {
		t.Fatalf("takeover preview: %v", err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, old); err != nil {
		t.Fatalf("takeover preview changed the writer: %v", err)
	}
	restart := RecoveryRestartRequest{Expected: old, Node: old.Owner, Operation: fixtureID(564),
		DefinitionSHA256: strings.Repeat("7", 64), Disk: current.Disk}
	if _, err := store.recoverRestart(ctx, RecoveryRestartPrepare, restart, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.recoverWriter(ctx, request, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) {
		t.Fatalf("an isolation receipt for an earlier ownership revision was reused: %v", err)
	}
	request.ReceiptID = fixtureID(565)
	if _, err := store.attestQuorumIsolation(ctx, inventory, destination, request.ReceiptID, verify); err != nil {
		t.Fatal(err)
	}
	wrongDisk := request
	wrongDisk.Disk.LocalDiskIdentity = strings.Repeat("8", 64)
	if _, err := store.recoverWriter(ctx, wrongDisk, true, verify); !errors.Is(err, ErrRecoveryDiskUnconfirmed) {
		t.Fatalf("takeover accepted a different disk: %v", err)
	}
	poweredOff.Store(false)
	if _, err := store.recoverWriter(ctx, request, true, verify); !errors.Is(err, ErrQuorumRecoveryIsolation) ||
		!strings.Contains(err.Error(), "is On") {
		t.Fatalf("takeover skipped the final physical check: %v", err)
	}
	poweredOff.Store(true)
	takenOver, err := store.recoverWriter(ctx, request, true, verify)
	if err != nil || takenOver.Version != 3 || takenOver.Claim != request.Claim() ||
		takenOver.LastTakeover.Previous != old || takenOver.RestartHold != (RecoveryRestart{}) {
		t.Fatalf("takeover did not advance to the replacement boot: %+v, %v", takenOver, err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, old); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the previous replacement boot could still write: %v", err)
	}
	if _, err := store.authorizeRecoveredWriter(ctx, takenOver.Claim); err != nil {
		t.Fatalf("new destination could not use the committed ownership: %v", err)
	}
	if again, err := store.recoverWriter(ctx, request, true, func(context.Context, []RecoveryWriter) error {
		return errors.New("already committed takeover repeated physical checks")
	}); err != nil || !again.equal(takenOver) {
		t.Fatalf("retry of committed takeover: %+v, %v", again, err)
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_FAILED_WRITER_REPLACED_OK")
	return takenOver
}
