//go:build linux

package cluster

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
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
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"virtualization-platform/storage-engine"
)

func testNativeVMQuorumArchive(t *testing.T, ctx context.Context, run func(string, ...string) []byte,
	etcd, compute string, archive []string, definition, unit string, volume storage.VMVolume,
	source OwnershipConnection, sourceMembers []*os.Process, previous Claim, destination NodeBoot, mode string) {
	t.Helper()
	restart := mode == "quorum_restart"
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

	store, _, _, authority, fresh, observer, signer := newOwnershipTestClusterWithObserverSigner(t, etcd)
	admin, err := newQuorumClient(fresh)
	check(err)
	defer admin.Close()
	enableMembershipAuthorization(t, admin)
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
		installQuorumFixtureProfile(t, directory, profile)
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
	if mode == "quorum_readiness" || mode == "quorum_finalize" {
		observation, err := ObserveHostQuorumRecovery(ctx, destination.NodeID)
		check(err)
		if !observation.Valid() || observation.State != "recovering" || observation.Verified != 0 ||
			len(observation.VMs) != 1 || observation.VMs[0].ID != previous.VM.ID ||
			observation.VMs[0].State != "awaiting-verification" || observation.VMs[0].Owner != destination.NodeID {
			t.Fatalf("unexpected recovery observation before verification: %+v", observation)
		}
		adminCert := filepath.Join(hostQuorumAdminDir, "client.pem")
		check(os.Rename(adminCert, adminCert+".held"))
		observerOnly, err := ObserveHostQuorumRecovery(ctx, destination.NodeID)
		check(os.Rename(adminCert+".held", adminCert))
		check(err)
		if !observerOnly.Valid() || observerOnly.State != "administrator-required" || len(observerOnly.VMs) != 0 {
			t.Fatalf("observer-only agent disclosed the quorum report: %+v", observerOnly)
		}
		run("zfs", "set", "readonly=on", volume.Dataset)
		args := []string{"metadata", "verify-recovered-vm", "--vm", previous.VM.ID}
		if result, err := exec.CommandContext(ctx, compute, args...).CombinedOutput(); err == nil || !strings.Contains(string(result), "read-only") {
			t.Fatalf("read-only system disk passed verification: %v\n%s", err, result)
		}
		run("zfs", "set", "readonly=off", volume.Dataset)
	}
	run(compute, "start", previous.VM.ID)
	verifyNativeGuestBoot(t, ctx, previous.VM.ID)
	switch mode {
	case "quorum_readiness", "quorum_finalize":
		pid := run("systemctl", "show", "-p", "MainPID", "--value", unit)
		var evidence RecoveryVMEvidence
		check(json.Unmarshal(run(compute, "metadata", "verify-recovered-vm", "--vm", previous.VM.ID), &evidence))
		if evidence.Writer != expected || evidence.Disk.Volume != volume.Ref || evidence.WriterRevision <= 0 ||
			!validRecoveryDigest(evidence.DefinitionRevision) {
			t.Fatalf("receipt does not match the live guest and original disk: %+v", evidence)
		}
		var report RecoveryReadiness
		check(json.Unmarshal(run(compute, "metadata", "recovery-readiness", "--cluster", previous.VM.ClusterID), &report))
		if len(report.VMs) != 1 || report.Verified != 1 || report.VMs[0].State != "verified" {
			t.Fatalf("recovery report has no verification for the live guest: %+v", report)
		}
		observed, err := ObserveHostQuorumRecovery(ctx, destination.NodeID)
		check(err)
		if !observed.Valid() || observed.Verified != 1 || len(observed.VMs) != 1 ||
			observed.VMs[0].State != "verified" || !observed.VMs[0].VerifiedAt.Equal(evidence.VerifiedAt) {
			t.Fatalf("the agent observation missed the saved verification: %+v", observed)
		}
		t.Log("BBHYPER_QUORUM_RECOVERY_OBSERVATION_OK")
		if strings.TrimSpace(string(pid)) == "0" || string(pid) != string(run("systemctl", "show", "-p", "MainPID", "--value", unit)) {
			t.Fatal("verifying the original disk restarted the running guest")
		}
		if err := store.Authorize(ctx, expected); !errors.Is(err, ErrOwnershipRecoveryHeld) {
			t.Fatalf("VM verification prematurely released the cluster hold: %v", err)
		}
		t.Log("BBHYPER_QUORUM_RECOVERY_LIVE_VM_VERIFIED_OK")
		if mode == "quorum_finalize" {
			releaseID, scopeReceipt := fixtureID(571), fixtureID(572)
			run(compute, "metadata", "attest-quorum-isolation", "--inventory", inventory, "--operation", scopeReceipt)
			args := []string{"metadata", "finalize-quorum-recovery", "--cluster", previous.VM.ClusterID, "--operation", releaseID,
				"--isolation-receipt", scopeReceipt}
			var preview RecoveryFinalization
			check(json.Unmarshal(run(compute, args...), &preview))
			if preview.State != "ready" || !errors.Is(store.Authorize(ctx, expected), ErrOwnershipRecoveryHeld) {
				t.Fatalf("preview changed the quarantine: %+v", preview)
			}
			var released RecoveryFinalization
			check(json.Unmarshal(run(compute, append(args, "--apply")...), &released))
			if released.State != "finalized" || released.VMs != 1 || string(pid) != string(run("systemctl", "show", "-p", "MainPID", "--value", unit)) {
				t.Fatalf("cutover did not preserve the running guest: %+v", released)
			}
			check(store.Authorize(ctx, expected))
			inactive, err := ObserveHostQuorumRecovery(ctx, destination.NodeID)
			check(err)
			if !inactive.Valid() || inactive.State != "inactive" || len(inactive.VMs) != 0 {
				t.Fatalf("the finalized recovery is still shown as active: %+v", inactive)
			}
			run("systemctl", "stop", unit)
			run(compute, "start", previous.VM.ID)
			verifyNativeGuestBoot(t, ctx, previous.VM.ID)
			t.Log("BBHYPER_QUORUM_RECOVERY_VM_BOOTED_AFTER_NORMAL_CUTOVER_OK")
		}
	case "quorum_restart":
		t.Log("BBHYPER_QUORUM_ARCHIVE_VM_BOOTED_AFTER_PLANNED_RESTART")
	case "quorum_takeover":
		run("systemctl", "stop", unit)
		failedNode := RecoveryWriter{NodeID: destination.NodeID, SystemUUID: fixtureID(556)}
		writeTakeoverRecoveryBMC(t, fencing, previous.VM.ClusterID, failedNode)
		configData, err := os.ReadFile(inventory)
		check(err)
		var scope RecoveryWriterInventory
		check(json.Unmarshal(configData, &scope))
		scope.TakeoverVM = previous.VM.ID
		scope.RetiredWriters = append(scope.RetiredWriters, failedNode)
		writeQuorumFixture(t, inventory, quorumFixtureJSON(t, scope))
		var machine map[string]any
		check(json.Unmarshal(body, &machine))
		newArchive := captureClusterRecoveryArchive(t, run, compute, t.TempDir(), destination.NodeID, previous.VM.ID, machine)
		check(os.Remove(definition))

		newNode := NodeBoot{NodeID: fixtureID(558), BootID: actualBoot.BootID}
		profile := enrollRecoveryReplacement(t, ctx, freshReader, admin, caPEM, signer, newNode.NodeID)
		installQuorumFixtureProfile(t, hostQuorumObserverDir, profile)
		writeQuorumFixture(t, "/etc/bbhyper-agent/agent-id", []byte(newNode.NodeID+"\n"))
		takeoverReceipt := fixtureID(559)
		run(compute, "metadata", "attest-quorum-isolation", "--inventory", inventory, "--operation", takeoverReceipt)
		takeover := append(newArchive, "--isolation-receipt", takeoverReceipt, "--source-stopped", "--apply")
		newClaim := Claim{VM: previous.VM, Owner: newNode, Generation: expected.Generation + 1}
		for _, state := range []string{"registered", "already-registered"} {
			var got struct {
				State     string
				Ownership Claim
			}
			check(json.Unmarshal(run(compute, takeover...), &got))
			if got.State != state || got.Ownership != newClaim {
				t.Fatalf("expected replacement registration %s: %+v", state, got)
			}
		}
		if _, err := store.authorizeRecoveredWriter(ctx, expected); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the lost writer retained its old disk claim: %v", err)
		}
		run(compute, "start", previous.VM.ID)
		verifyNativeGuestBoot(t, ctx, previous.VM.ID)
		t.Log("BBHYPER_QUORUM_ARCHIVE_VM_BOOTED_AFTER_FAILED_WRITER_TAKEOVER")
	default:
		t.Log("BBHYPER_QUORUM_ARCHIVE_VM_BOOTED_FROM_ORIGINAL_VOLUME")
	}
}

func installQuorumFixtureProfile(t *testing.T, directory, profile string) {
	t.Helper()
	for _, name := range []string{"quorum.json", "ca.pem", "client.pem", "client-key.pem"} {
		body, err := os.ReadFile(filepath.Join(profile, name))
		if err != nil {
			t.Fatal(err)
		}
		writeQuorumFixture(t, filepath.Join(directory, name), body)
	}
}

func enrollRecoveryReplacement(t *testing.T, ctx context.Context, config OwnershipConnection, admin *clientv3.Client, caPEM, key []byte, node string) string {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := admin.UserAddWithOptions(ctx, node, "", &clientv3.UserAddOptions{NoPassword: true})
	check(err)
	_, err = admin.UserGrantRole(ctx, node, "vm-observer")
	check(err)
	csrPEM, private, err := newQuorumCSR(node, "")
	check(err)
	defer clear(private)
	csr, _ := pem.Decode(csrPEM)
	request, err := x509.ParseCertificateRequest(csr.Bytes)
	check(err)
	now := time.Now().UTC()
	certificateSigner, err := quorumSigner(caPEM, key, now)
	check(err)
	certificate, err := certificateSigner.issue(request, now, x509.ExtKeyUsageClientAuth)
	check(err)
	config.ClientCert, err = tls.X509KeyPair(certificate, private)
	check(err)
	return writeHostOwnershipFixture(t, config, certificateSigner.ca.Raw)
}

func writeTakeoverRecoveryBMC(t *testing.T, directory, clusterID string, writer RecoveryWriter) {
	t.Helper()
	const system = "/redfish/v1/Systems/stopped-recovery-writer"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if r.Method != http.MethodGet || r.URL.Path != system || !ok || user != "observer" || password != "fixture-only" {
			t.Error("unexpected Redfish request", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(redfishSystem{Path: system, UUID: writer.SystemUUID, SystemType: "Physical",
			PowerState: "Off", PowerRestorePolicy: "AlwaysOff"})
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(directory, writer.NodeID)
	writeQuorumFixture(t, path+".json", quorumFixtureJSON(t, redfishTarget{
		ClusterID: clusterID, Origin: server.URL, SystemPath: system, SystemUUID: writer.SystemUUID, Username: "observer",
	}))
	writeQuorumFixture(t, path+"-ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	writeQuorumFixture(t, path+"-password", []byte("fixture-only\n"))
}
