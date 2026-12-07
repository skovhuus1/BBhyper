//go:build linux

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"virtualization-platform/storage-engine"
)

func testNativeVMQuorumArchive(t *testing.T, ctx context.Context, run func(string, ...string) []byte,
	etcd, compute string, archive []string, definition, unit string, volume storage.VMVolume,
	source OwnershipConnection, sourceMembers []*os.Process, previous Claim, destination NodeBoot, restart bool) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	oldAdmin, err := newQuorumClient(source)
	check(err)
	enableMembershipAuthorization(t, oldAdmin)
	check(oldAdmin.Close())
	snapshot := filepath.Join(t.TempDir(), "lost-quorum.db")
	file, err := os.OpenFile(snapshot, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	check(err)
	check(errors.Join(writeQuorumSnapshot(ctx, source, file), file.Close()))
	configJSON := quorumFixtureJSON(t, hostOwnershipConfig{ClusterID: previous.VM.ClusterID, EtcdClusterID: source.ClusterID})
	evidence, err := ReadArchivedQuorumState(ctx, snapshot, configJSON)
	check(err)
	raw, err := os.ReadFile(snapshot)
	check(err)
	for _, member := range sourceMembers {
		check(member.Kill())
	}

	store, _, _, authority, fresh, observer := newOwnershipTestClusterWithObserver(t, etcd)
	admin, err := newQuorumClient(fresh)
	check(err)
	enableMembershipAuthorization(t, admin)
	check(admin.Close())
	hold, err := holdQuorumRecovery(ctx, fresh, previous.Owner.NodeID, fmt.Sprintf("%x", sha256.Sum256(raw)), evidence)
	check(err)
	caPEM, err := os.ReadFile(filepath.Join(authority, "ca.pem"))
	check(err)
	ca, _ := pem.Decode(caPEM)
	if ca == nil {
		t.Fatal("fresh quorum is missing its CA certificate")
	}
	freshReader := fresh
	freshReader.ClientCert = observer
	profiles := map[string]string{
		hostQuorumAdminDir:    writeHostOwnershipFixture(t, fresh, ca.Bytes),
		hostQuorumObserverDir: writeHostOwnershipFixture(t, freshReader, ca.Bytes),
	}
	check(os.Mkdir(hostQuorumAdminDir, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(hostQuorumAdminDir) })
	for directory, profile := range profiles {
		for _, name := range []string{"quorum.json", "ca.pem", "client.pem", "client-key.pem"} {
			body, err := os.ReadFile(filepath.Join(profile, name))
			check(err)
			writeQuorumFixture(t, filepath.Join(directory, name), body)
		}
	}

	const fencing = "/etc/bbhyper/fencing"
	const system = "/redfish/v1/Systems/recovery-test"
	check(os.Mkdir(fencing, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(fencing) })
	id := fixtureID(545)
	var powered atomic.Bool
	bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if r.Method != http.MethodGet || r.URL.Path != system || !ok || user != "observer" || password != "fixture-only" {
			t.Error("unexpected Redfish request", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		power := "Off"
		if powered.Load() {
			power = "On"
		}
		_ = json.NewEncoder(w).Encode(redfishSystem{Path: system, UUID: id, SystemType: "Physical",
			PowerState: power, PowerRestorePolicy: "AlwaysOff"})
	}))
	t.Cleanup(bmc.Close)
	writer := filepath.Join(fencing, previous.Owner.NodeID)
	writeQuorumFixture(t, writer+".json", quorumFixtureJSON(t, redfishTarget{
		ClusterID: previous.VM.ClusterID, Origin: bmc.URL, SystemPath: system, SystemUUID: id, Username: "observer",
	}))
	writeQuorumFixture(t, writer+"-ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bmc.Certificate().Raw}))
	writeQuorumFixture(t, writer+"-password", []byte("fixture-only\n"))
	inventory := filepath.Join(fencing, "recovery-inventory.json")
	writeQuorumFixture(t, inventory, quorumFixtureJSON(t, RecoveryWriterInventory{
		Version: 1, ClusterID: hold.ClusterID, ArchiveSHA256: hold.ArchiveSHA256, SourceEtcd: hold.SourceEtcd, TargetEtcd: hold.TargetEtcd,
		StorageIsolationReference: "disposable VM storage", RetiredWriters: []RecoveryWriter{{NodeID: previous.Owner.NodeID, SystemUUID: id}},
	}))
	actualBoot := destination
	command := func(args ...string) *exec.Cmd { return exec.CommandContext(ctx, compute, args...) }
	if restart {
		// Run the old boot's recovery and shutdown checkpoint in a private
		// mount namespace. systemd keeps the actual boot ID for the VM start.
		destination.BootID = fixtureID(550)
		bootFile := filepath.Join(t.TempDir(), "boot-id")
		writeQuorumFixture(t, bootFile, []byte(destination.BootID+"\n"))
		command = func(args ...string) *exec.Cmd {
			prefix := []string{"--mount", "--propagation", "private", "bash", "-ec",
				`mount --bind "$1" /proc/sys/kernel/random/boot_id; shift; exec "$@"`, "recovery-restart-test", bootFile, compute}
			return exec.CommandContext(ctx, "unshare", append(prefix, args...)...)
		}
	}
	runForBoot := func(args ...string) []byte {
		t.Helper()
		body, err := command(args...).CombinedOutput()
		if err != nil {
			t.Fatalf("compute %v: %v\n%s", args, err, body)
		}
		return body
	}
	operation := fixtureID(546)
	runForBoot("metadata", "attest-quorum-isolation", "--inventory", inventory, "--operation", operation)
	recoverArgs := append(archive, "--isolation-receipt", operation)
	apply := append(recoverArgs, "--source-stopped", "--apply")
	reject := func(want string) {
		t.Helper()
		out, err := command(apply...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("recovery should fail with %q: %v\n%s", want, err, out)
		}
		if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected recovery published a definition: %v", err)
		}
	}

	run("zfs", "set", "readonly=on", volume.Dataset)
	reject("read-write")
	run("zfs", "set", "readonly=off", volume.Dataset)
	powered.Store(true)
	reject("is On")
	powered.Store(false)
	expected := Claim{VM: previous.VM, Owner: destination, Generation: previous.Generation + 1}
	for _, attempt := range []struct {
		args []string
		want string
	}{{recoverArgs, "ready"}, {apply, "registered"}, {apply, "already-registered"}} {
		var got struct {
			State            string
			Ownership        Claim
			IsolationReceipt string `json:"isolationReceiptId"`
		}
		check(json.Unmarshal(runForBoot(attempt.args...), &got))
		if got.State != attempt.want || got.Ownership != expected || got.IsolationReceipt != operation {
			t.Fatalf("expected %s and exact recovered ownership: %+v", attempt.want, got)
		}
	}
	if err := store.Authorize(ctx, previous); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("the archived writer regained normal ownership: %v", err)
	}
	body, err := os.ReadFile(definition)
	check(err)
	var recovered struct {
		StartPolicy struct{ Autostart bool }
	}
	check(json.Unmarshal(body, &recovered))
	if recovered.StartPolicy.Autostart || strings.TrimSpace(string(run("systemctl", "show", "-p", "MainPID", "--value", unit))) != "0" {
		t.Fatal("archive registration started the VM or enabled automatic startup")
	}
	if restart {
		if out, err := exec.CommandContext(ctx, compute, "start", previous.VM.ID).CombinedOutput(); err == nil {
			t.Fatalf("the current boot reused another boot's write ownership: %s", out)
		}
		if state := strings.TrimSpace(string(run("systemctl", "show", "-p", "ActiveState", "--value", unit))); state != "failed" {
			t.Fatalf("expected the blocked startup to leave the stopped unit marked failed, got %q", state)
		}
		restartID, newReceipt := fixtureID(551), fixtureID(552)
		base := []string{"metadata", "restart-recovered-vm", "--vm", previous.VM.ID, "--operation", restartID}
		runForBoot(append(append([]string{}, base...), "--phase", "prepare", "--apply")...)
		if _, err := store.authorizeRecoveredWriter(ctx, expected); !errors.Is(err, ErrOwnershipRecoveryHeld) {
			t.Fatalf("checkpoint did not stop the old writer: %v", err)
		}
		run(compute, "metadata", "attest-quorum-isolation", "--inventory", inventory, "--operation", newReceipt)
		resume := append(base, "--phase", "resume", "--isolation-receipt", newReceipt, "--apply")
		for range 2 {
			var restarted struct {
				Ownership Claim
			}
			check(json.Unmarshal(run(compute, resume...), &restarted))
			if restarted.Ownership != (Claim{VM: previous.VM, Owner: actualBoot, Generation: expected.Generation + 1}) {
				t.Fatalf("new boot did not receive the next generation: %+v", restarted)
			}
		}
	}
	run(compute, "start", previous.VM.ID)
	verifyNativeGuestBoot(t, ctx, previous.VM.ID)
	if restart {
		t.Log("BBHYPER_QUORUM_ARCHIVE_VM_BOOTED_AFTER_PLANNED_RESTART")
	} else {
		t.Log("BBHYPER_QUORUM_ARCHIVE_VM_BOOTED_FROM_ORIGINAL_VOLUME")
	}
}
