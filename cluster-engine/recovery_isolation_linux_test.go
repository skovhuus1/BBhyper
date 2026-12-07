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

func testNativeQuorumIsolation(t *testing.T, ctx context.Context, store *OwnershipStore, hold QuorumRecoveryHold, former Claim) {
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
	for _, writer := range []RecoveryWriter{first, second} {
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
			if writer == second && !secondPoweredOff.Load() {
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
	if mutations.Load() != 0 || requests.Load() < 8 {
		t.Fatalf("unexpected observations or attempted Redfish mutations: observed=%d changes=%d", requests.Load(), mutations.Load())
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_PRIOR_WRITERS_ATTESTED_OK")
}
