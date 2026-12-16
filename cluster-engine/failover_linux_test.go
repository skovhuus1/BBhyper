//go:build linux

package cluster

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeClusterVMFailover(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_FAILOVER") != "1" {
		t.Skip("requires a disposable systemd host with etcd, BBHyper, OpenZFS and QEMU")
	}
	t.Run("incoming live update", func(t *testing.T) { testNativeVMFailover(t, "incoming") })
	t.Run("federated live migration", func(t *testing.T) { testNativeVMFailover(t, "federated") })
	t.Run("rolling update", func(t *testing.T) { testNativeVMFailover(t, "rollout") })
	t.Run("manual handoff", func(t *testing.T) { testNativeVMFailover(t, "manual") })
	t.Run("approved HA recovery", func(t *testing.T) { testNativeVMFailover(t, "approved") })
	t.Run("automatic HA recovery", func(t *testing.T) { testNativeVMFailover(t, "automatic") })
	t.Run("quorum archive recovery", func(t *testing.T) { testNativeVMFailover(t, "quorum") })
	t.Run("quorum recovered VM restart", func(t *testing.T) { testNativeVMFailover(t, "quorum_restart") })
	t.Run("quorum recovered VM takeover", func(t *testing.T) { testNativeVMFailover(t, "quorum_takeover") })
	t.Run("quorum recovered VM verification", func(t *testing.T) { testNativeVMFailover(t, "quorum_readiness") })
	t.Run("quorum recovered VM finalization", func(t *testing.T) { testNativeVMFailover(t, "quorum_finalize") })
}

func testNativeVMFailover(t *testing.T, mode string) {
	quorumRecovery := strings.HasPrefix(mode, "quorum")
	ha := mode == "approved" || mode == "automatic"
	automatic := mode == "automatic"
	checkAdapters := mode == "approved" && os.Getenv("BBHYPER_TEST_MULTIPLE_NICS") == "1"
	etcd, compute := os.Getenv("BBHYPER_TEST_ETCD_BINARY"), os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if os.Geteuid() != 0 || !filepath.IsAbs(etcd) || !filepath.IsAbs(compute) {
		t.Fatal("failover test requires root and absolute paths to etcd and BBHyper Compute")
	}
	const (
		definitions = "/etc/bbhyper/vms"
		identity    = "/etc/bbhyper-agent"
		ownership   = "/etc/bbhyper/ownership"
	)
	for _, directory := range []string{identity, ownership, hostQuorumAdminDir, "/etc/bbhyper/fencing"} {
		if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the failover fixture requires an unused directory %s: %v", directory, err)
		}
	}
	store, members, _, authority, configuration, nodeCert := newOwnershipTestClusterWithObserver(t, etcd)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	run := func(name string, args ...string) []byte {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(72)}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	source := NodeBoot{NodeID: fixtureID(73), BootID: fixtureID(74)}
	destination := NodeBoot{NodeID: fixtureID(75), BootID: strings.TrimSpace(string(boot))}
	if ha || quorumRecovery {
		destination.NodeID = fixtureID(37) // Subject of the fixture node certificate.
	}
	if mode == "rollout" || mode == "incoming" || mode == "federated" {
		source.BootID = destination.BootID
	}
	previous, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{identity, ownership} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(directory) })
	}
	writeQuorumFixture(t, identity+"/agent-id", []byte(destination.NodeID+"\n"))
	for _, name := range []string{"quorum.json", "ca.pem", "client.pem", "client-key.pem"} {
		value, err := os.ReadFile(filepath.Join(authority, name))
		if err != nil {
			t.Fatal(err)
		}
		writeQuorumFixture(t, filepath.Join(ownership, name), value)
		clear(value)
	}

	if mode == "rollout" || mode == "incoming" || mode == "federated" {
		testRolloutHandoff(t, ctx, compute, store, previous, destination, run, mode != "rollout", mode == "federated")
		return
	}
	files := t.TempDir()
	pool := fmt.Sprintf("bbh-failover-%d", os.Getpid())
	left, right := filepath.Join(files, "left"), filepath.Join(files, "right")
	run("truncate", "-s", "4G", left, right)
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, "mirror", left, right)
	t.Cleanup(func() {
		if output, err := exec.Command("zpool", "destroy", pool).CombinedOutput(); err != nil {
			t.Errorf("destroy disposable failover pool: %v: %s", err, output)
		}
	})
	guid := strings.TrimSpace(string(run("zpool", "get", "-Hp", "-o", "value", "guid", pool)))
	volume, err := storage.CreateVMVolume(ctx, vm.ID, guid, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	object, sector := filepath.Join(files, "serial.o"), filepath.Join(files, "serial.raw")
	run("as", "--32", "-o", object, "../compute-engine/testdata/serial-boot.S")
	run("objcopy", "-O", "binary", "-j", ".text", object, sector)
	bootSector, err := os.ReadFile(sector)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := storage.OpenVMVolumeDevice(ctx, vm.ID, volume.Ref, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	_, ioErr := dev.WriteAt(bootSector, 0)
	if err := errors.Join(ioErr, dev.Sync(), dev.Close()); err != nil {
		t.Fatal(err)
	}
	definition := filepath.Join(definitions, vm.ID+".json")
	if _, err := os.Lstat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the fixture definition already exists: %v", err)
	}
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		_ = os.Remove(definition)
	})
	machine := map[string]any{
		"version": 3, "id": vm.ID, "name": "Fenced ZFS takeover", "vcpus": 1,
		"memoryMiB": 128, "diskGiB": 1, "zfsVolume": volume.Ref, "ownership": previous,
	}
	if quorumRecovery {
		machine["startPolicy"] = map[string]any{"autostart": true}
		archive := captureClusterRecoveryArchive(t, run, compute, files, source.NodeID, vm.ID, machine)
		testNativeVMQuorumArchive(t, ctx, run, etcd, compute, archive, definition, unit, volume, configuration, members, previous, destination, mode)
		return
	}
	const additionalVLAN = 3425
	destinationGroup := network.PortGroup{VLAN: additionalVLAN, Name: "Failover fixture", Generation: network.GroupRevision("ha-secondary")}
	groupFile := filepath.Join(network.GroupsDir, fmt.Sprintf("%d.json", additionalVLAN))
	if checkAdapters {
		if err := os.MkdirAll(network.GroupsDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := network.PublishGroupRecord(network.GroupsDir, network.GroupRecord{PortGroup: destinationGroup, Revision: destinationGroup.Generation}, false); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(groupFile) })
		machine["version"] = 5 // Definition version for a VM with additional network adapters.
		machine["networkVlan"] = 1
		machine["networkGeneration"] = network.GroupRevision("builtin:1")
		machine["additionalNetworkAdapters"] = []network.VMPort{{Slot: 1, VLAN: additionalVLAN, Generation: destinationGroup.Generation}}
	}
	var archiveArgs []string
	handoff := Handoff{ID: fixtureID(76), Previous: previous, Destination: destination}
	var rejectArchive func(string, ...string)
	if !ha {
		original := maps.Clone(machine)
		original["startPolicy"] = map[string]any{"autostart": true}
		archiveArgs = captureClusterRecoveryArchive(t, run, compute, files, source.NodeID, vm.ID, original)
		rejectArchive = func(want string, args ...string) {
			t.Helper()
			arguments := append(append([]string{}, archiveArgs...), "--apply", "--source-stopped")
			out, err := exec.CommandContext(ctx, compute, append(arguments, args...)...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), want) {
				t.Fatalf("expected archive registration to fail with %q: %v\n%s", want, err, out)
			}
			if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected archive registration published a definition: %v", err)
			}
		}
		var preview struct {
			State           string
			SourceOwnership Claim
		}
		if err := json.Unmarshal(run(compute, archiveArgs...), &preview); err != nil ||
			preview.State != "awaiting-fenced-handoff" || preview.SourceOwnership != previous {
			t.Fatalf("archive did not report the verified source ownership: %+v, %v", preview, err)
		}
		rejectArchive("requires --handoff")
		rejectArchive(ErrFencingUnconfirmed.Error(), "--handoff", handoff.ID)
	}
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	revision := func() string {
		t.Helper()
		return strings.TrimSpace(string(run(compute, "definition-revision", vm.ID)))
	}
	before := revision()
	args := []string{"vm-ownership-activate", "--vm", vm.ID, "--cluster", vm.ClusterID, "--handoff", handoff.ID, "--previous-revision"}
	reject := func(want string, rev string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, compute, append(args, rev)...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) || revision() != before {
			t.Fatalf("expected %q and an unchanged definition: %v\n%s", want, err, out)
		}
		if pid := strings.TrimSpace(string(run("systemctl", "show", "-p", "MainPID", "--value", unit))); pid != "0" {
			t.Fatalf("the rejected activation started the VM: PID %s", pid)
		}
	}
	reject(ErrFencingUnconfirmed.Error(), before)
	activateArgs := append(args, before)
	var claim Claim
	var stopSource func() (uint64, error)
	if ha {
		handoff.HAApproval = fixtureID(77)
		client, err := newQuorumClient(configuration)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		// Only the approved automatic fixture has an active source writer.
		// Its final acknowledged record must survive losing the source lease.
		if automatic {
			writer, err := storage.OpenVMVolumeDevice(ctx, vm.ID, volume.Ref, 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			stopSource = startFixtureWriter(t, ctx, writer)
			defer stopSource()
		}
		sourceLease, posts := prepareNativeHARecovery(t, ctx, store, client, nodeCert, handoff, before, volume.Ref,
			func(fence context.Context) error {
				if automatic {
					state, err := store.Observe(fence, vm)
					if err != nil || state.Claim != previous || state.Pending == nil || state.Fenced != nil {
						return fmt.Errorf("ownership changed before source isolation: %v", err)
					}
					seq, err := stopSource()
					if err != nil || seq < 2 {
						return fmt.Errorf("source termination not confirmed: %d writes, %v", seq, err)
					}
					return nil
				}
				out, err := exec.CommandContext(fence, "zfs", "set", "readonly=on", volume.Dataset).CombinedOutput()
				if err != nil {
					return fmt.Errorf("make the fixture disk read-only during fencing: %w: %s", err, out)
				}
				return nil
			})
		if automatic {
			installNativeHATimerFixture(t, haFailoverTimer, haFailoverService)
			run(compute, "cluster-ha", "enable-failover")
			run("systemctl", "is-active", "--quiet", haFailoverTimer)
			if _, err := client.Revoke(ctx, sourceLease); err != nil {
				t.Fatal(err)
			}
			if out := strings.TrimSpace(string(run(compute, "cluster-ha", "run-failover"))); out != "[]" || posts.Load() != 0 {
				t.Fatalf("the automatic worker used a policy without consent: %q, posts=%d", out, posts.Load())
			}
			renewed, err := client.Grant(ctx, 90)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Put(ctx, hostPresenceKey(vm.ClusterID, source.NodeID),
				string(quorumFixtureJSON(t, source)), clientv3.WithLease(renewed.ID))
			if err != nil {
				t.Fatal(err)
			}
			handoff.HAApproval = fixtureID(82)
			resources := HAResources{VCPUs: 1, MemoryMiB: 128}
			_, err = store.changeHAProtection(ctx, HAProtectionChange{
				VM: vm, OperationID: handoff.HAApproval, ExpectedGeneration: 1,
				Plan: &HAPlan{Source: previous, DefinitionRevision: before, Volume: volume.Ref,
					DiskBytes: 1 << 30, Destinations: []string{destination.NodeID}, Automatic: true, Resources: resources},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = store.changeHAAdmission(ctx, HAAdmissionChange{ClusterID: vm.ClusterID, OperationID: fixtureID(83),
				Plan: &HAAdmissionPlan{Failures: 1, Hosts: []HAHostBudget{
					{NodeID: source.NodeID, Available: resources}, {NodeID: destination.NodeID, Available: resources},
				}}})
			if err != nil {
				t.Fatal(err)
			}
			if out := strings.TrimSpace(string(run(compute, "cluster-ha", "run-failover"))); out != "[]" || posts.Load() != 0 {
				t.Fatalf("a live source reached automated failover: %q, posts=%d", out, posts.Load())
			}
			if _, err := client.Revoke(ctx, renewed.ID); err != nil {
				t.Fatal(err)
			}
			current := waitForNativeHAStart(t, ctx, store, vm, haFailoverService)
			if current.Fenced == nil || current.Fenced.Handoff.HAApproval != handoff.HAApproval ||
				current.Fenced.Handoff.Destination != destination || !current.Fenced.Handoff.HAAutomatic || posts.Load() != 1 {
				t.Fatalf("automatic failover did not transfer to the approved writer: %+v, posts=%d", current, posts.Load())
			}
			claim = current.Claim
			t.Cleanup(func() {
				if posts.Load() != 1 {
					t.Errorf("automatic failover requested fencing twice: %d", posts.Load())
				}
			})
		} else {
			activateArgs = []string{"cluster-ha", "recover", "--cluster", vm.ClusterID, "--vm", vm.ID,
				"--approval", handoff.HAApproval, "--handoff", handoff.ID, "--confirm-power-off"}
			out, err := exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), ErrHAHandoffBlocked.Error()) || posts.Load() != 0 || revision() != before {
				t.Fatalf("healthy source reached HA fencing or changed the definition: %v\n%s", err, out)
			}
			if _, err := client.Revoke(ctx, sourceLease); err != nil {
				t.Fatal(err)
			}
			if checkAdapters {
				if err := os.Remove(groupFile); err != nil {
					t.Fatal(err)
				}
				missing, err := exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
				if err == nil || !strings.Contains(string(missing), "no such file or directory") || posts.Load() != 0 || revision() != before {
					t.Fatalf("HA accepted an absent secondary port group or requested fencing: %v\n%s", err, missing)
				}
				replacement := destinationGroup
				replacement.Generation = network.GroupRevision("replaced-ha-secondary")
				if err := network.PublishGroupRecord(network.GroupsDir, network.GroupRecord{PortGroup: replacement, Revision: replacement.Generation}, false); err != nil {
					t.Fatal(err)
				}
				changed, err := exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
				if err == nil || !strings.Contains(string(changed), network.ErrGroupChanged.Error()) || posts.Load() != 0 || revision() != before {
					t.Fatalf("HA accepted a stale secondary port group or requested fencing: %v\n%s", err, changed)
				}
				if err := network.PublishGroupRecord(network.GroupsDir, network.GroupRecord{PortGroup: destinationGroup, Revision: destinationGroup.Generation}, true); err != nil {
					t.Fatal(err)
				}
			}
			run("zfs", "set", "readonly=on", volume.Dataset)
			out, err = exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), "verify OpenZFS volume before fencing") || posts.Load() != 0 || revision() != before {
				t.Fatalf("HA accepted an already read-only volume before fencing: %v\n%s", err, out)
			}
			untouched, err := store.Observe(ctx, vm)
			if err != nil || untouched.Claim != previous || untouched.Pending != nil || untouched.Fenced != nil {
				t.Fatalf("unusable storage changed ownership: %+v, %v", untouched, err)
			}

			readinessArgs := []string{"cluster-ha", "report-readiness", vm.ClusterID, vm.ID}
			out, err = exec.CommandContext(ctx, compute, readinessArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), "verify OpenZFS volume before fencing") {
				t.Fatalf("a read-only staged VM reported readiness: %v %s", err, out)
			}
			run("zfs", "set", "readonly=off", volume.Dataset)
			handoff.HAPlacement = true
			activateArgs = append(activateArgs, "--require-placement")
			out, err = exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), ErrHAPlacementChanged.Error()) || posts.Load() != 0 {
				t.Fatalf("a host without readiness could request fencing: %v %s", err, out)
			}
			run(compute, readinessArgs...)
			var placement HAPlacement
			if err := json.Unmarshal(run(compute, "cluster-ha", "placement", vm.ClusterID, vm.ID), &placement); err != nil ||
				placement.Destination == nil || *placement.Destination != handoff.Destination || placement.ApprovalID != handoff.HAApproval {
				t.Fatalf("the placement command did not select the validated boot: %+v, %v", placement, err)
			}
			old := handoff
			old.Destination.BootID = fixtureID(79)
			destinationKey := hostPresenceKey(vm.ClusterID, handoff.Destination.NodeID)
			_, err = client.Put(ctx, destinationKey, string(quorumFixtureJSON(t, old.Destination)), clientv3.WithIgnoreLease())
			if err != nil {
				t.Fatal(err)
			}
			lease, err := client.Grant(ctx, 30)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.recordHAReadiness(ctx, HAReadiness{VM: vm, Destination: old.Destination,
				ApprovalID: old.HAApproval, DefinitionRevision: before}, lease.ID); err != nil {
				t.Fatal(err)
			}
			if err := store.reserveHAHandoff(ctx, old); err != nil {
				t.Fatal(err)
			}
			_, err = client.Put(ctx, destinationKey, string(quorumFixtureJSON(t, handoff.Destination)), clientv3.WithIgnoreLease())
			if err != nil {
				t.Fatal(err)
			}
			out, err = exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), ErrHAReadinessUnconfirmed.Error()) || posts.Load() != 0 {
				t.Fatalf("the reserved host's outdated readiness reached Redfish: %v %s", err, out)
			}
			var ready HAReadiness
			if err := json.Unmarshal(run(compute, readinessArgs...), &ready); err != nil ||
				ready.Destination != handoff.Destination || ready.VM != vm || ready.DefinitionRevision != before {
				t.Fatalf("the current boot could not report validated readiness: %+v, %v", ready, err)
			}
			out, err = exec.CommandContext(ctx, compute, activateArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), "requires the original verified writable OpenZFS volume") ||
				posts.Load() != 1 || revision() != before {
				t.Fatalf("HA accepted a read-only volume or skipped confirmed fencing: %v\n%s", err, out)
			}
			current, err := store.Observe(ctx, vm)
			if err != nil || !current.completed(handoff) || current.HAStartConfirmed {
				t.Fatalf("the fenced recovery did not remain pending startup: %+v, %v", current, err)
			}
			claim = current.Claim
			reject("does not match the recorded source revision", strings.Repeat("0", 64))
			run("zfs", "set", "readonly=off", volume.Dataset)
			installNativeHATimerFixture(t, haActivationTimer, haActivationService)
			run(compute, "cluster-ha", "enable-activation")
			run("systemctl", "is-active", "--quiet", haActivationTimer)
			current = waitForNativeHAStart(t, ctx, store, vm, haActivationService)
			if current.Claim != claim || posts.Load() != 1 {
				t.Fatalf("host worker changed the fenced claim or requested a second fence: %+v, posts=%d", current, posts.Load())
			}
			t.Cleanup(func() {
				if posts.Load() != 1 {
					t.Errorf("retry sent another physical fencing request: %d", posts.Load())
				}
			})
		}
	} else {
		_, err = store.Transfer(ctx, handoff, testFencer(func(context.Context, Handoff) (FenceProof, error) {
			return FenceProof{}, errors.New("fixture source still active")
		}))
		if !errors.Is(err, ErrFencingUnconfirmed) {
			t.Fatalf("expected pending fencing: %v", err)
		}
		reject(ErrOwnershipInHandoff.Error(), before)
		claim, err = store.Transfer(ctx, handoff, testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
			return FenceProof{Handoff: move, Evidence: "fixture confirmed the former writer was isolated"}, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		reject("does not match the recorded source revision", strings.Repeat("0", 64))
		run("zfs", "set", "readonly=on", volume.Dataset)
		reject("requires the original verified writable OpenZFS volume", before)
		run("zfs", "set", "readonly=off", volume.Dataset)
	}
	activate := func(expectedState string) {
		t.Helper()
		var result struct {
			HandoffID string
			Ownership Claim
			Revision  string
			State     string
		}
		if err := json.Unmarshal(run(compute, activateArgs...), &result); err != nil ||
			result.HandoffID != handoff.ID || result.Ownership != claim || result.State != expectedState || result.Revision != revision() {
			t.Fatalf("unexpected failover result %+v: %v", result, err)
		}
	}
	if !automatic {
		activate("running")
	}
	pid := string(run("systemctl", "show", "-p", "MainPID", "--value", unit))
	if automatic {
		if out := strings.TrimSpace(string(run(compute, "cluster-ha", "run-failover"))); out != "[]" {
			t.Fatalf("automatic worker repeated a completed failover: %q", out)
		}
	} else {
		activate("running")
	}
	if replay := string(run("systemctl", "show", "-p", "MainPID", "--value", unit)); pid == "0\n" || pid != replay {
		t.Fatalf("retry restarted or failed to start the VM: %s -> %s", pid, replay)
	}
	if checkAdapters {
		for slot, vlan := range []int{1, additionalVLAN} {
			tap := network.TapName(network.VMPortID(vm.ID, uint8(slot)))
			tag := strings.TrimSpace(string(run("ovs-vsctl", "--timeout=3", "get", "Port", tap, "tag")))
			if tag != fmt.Sprint(vlan) {
				t.Fatalf("destination connected slot %d to %q instead of VLAN %d", slot, tag, vlan)
			}
		}
		t.Log("BBHYPER_HA_MULTIPLE_ADAPTERS_OK")
	}
	if !ha {
		run("systemctl", "stop", unit)
		if err := os.Remove(definition); err != nil {
			t.Fatal(err)
		}
		rejectArchive(ErrOwnershipConflict.Error(), "--handoff", fixtureID(78))
		writeQuorumFixture(t, identity+"/agent-id", []byte(fixtureID(78)+"\n"))
		rejectArchive(ErrOwnershipConflict.Error(), "--handoff", handoff.ID)
		writeQuorumFixture(t, identity+"/agent-id", []byte(destination.NodeID+"\n"))
		run("zfs", "set", "readonly=on", volume.Dataset)
		rejectArchive("read-write", "--handoff", handoff.ID)
		run("zfs", "set", "readonly=off", volume.Dataset)

		apply := append(archiveArgs, "--apply", "--source-stopped", "--handoff", handoff.ID)
		for _, want := range []string{"registered", "already-registered"} {
			var got struct {
				State           string
				HandoffID       string
				Ownership       Claim
				SourceOwnership Claim
			}
			err := json.Unmarshal(run(compute, apply...), &got)
			if err != nil || got.State != want || got.HandoffID != handoff.ID || got.Ownership != claim || got.SourceOwnership != previous {
				t.Fatalf("archive registration %s: %+v, %v", want, got, err)
			}
		}
		body, err := os.ReadFile(definition)
		if err != nil {
			t.Fatal(err)
		}
		var recovered struct {
			Ownership   Claim
			StartPolicy struct{ Autostart bool }
		}
		if err := json.Unmarshal(body, &recovered); err != nil || recovered.StartPolicy.Autostart || recovered.Ownership != claim {
			t.Fatalf("restored definition retained autostart or lost the adopted claim: %+v, %v", recovered, err)
		}
		if got := strings.TrimSpace(string(run("systemctl", "show", "-p", "MainPID", "--value", unit))); got != "0" {
			t.Fatalf("registering archived metadata started the VM: PID %s", got)
		}
		run(compute, "start", vm.ID)
	}
	verifyNativeGuestBoot(t, ctx, vm.ID)
	if err := AuthorizeNodeClaim(ctx, ownership, source, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the source claim regained write access: %v", err)
	}
	if !ha {
		t.Log("BBHYPER_ARCHIVED_CLUSTER_VM_BOOTED_WITH_FENCED_OWNERSHIP")
	}
	if ha {
		state, err := store.Observe(ctx, vm)
		if err != nil || !state.HAStartConfirmed || state.Fenced == nil {
			t.Fatalf("the VM is missing its fenced start confirmation: %+v, %v", state, err)
		}
		page, err := ReadLocalHAEvents(ctx, handoff.Destination.NodeID, HAEventCursor{})
		if err != nil || page == nil || len(page.Entries) != 1 || page.Entries[0].Event.Handoff != state.Fenced.Handoff {
			t.Fatalf("the destination could not retrieve its confirmed HA event: %+v, %v", page, err)
		}
		run("systemctl", "stop", unit)
		command := "resume-activations"
		if automatic {
			seq, err := stopSource()
			if err != nil {
				t.Fatal(err)
			}
			recovered, err := storage.OpenVMVolumeForRead(ctx, vm.ID, volume.Ref, 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			var last [4096]byte
			_, readErr := recovered.ReadAt(last[:], fixtureRecordOffset(seq))
			if err := errors.Join(readErr, recovered.Close()); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < len(last); i += 8 {
				if binary.LittleEndian.Uint64(last[i:]) != seq {
					t.Fatal("missing or torn final source write")
				}
			}
			t.Logf("verified automatic HA takeover after %d synced fixture writes", seq)
			command = "run-failover"
		} else {
			activate("stopped")
		}
		if out := strings.TrimSpace(string(run(compute, "cluster-ha", command))); out != "[]" {
			t.Fatalf("a stopped guest was still eligible for automated activation: %s", out)
		}
		if actual := string(run("systemctl", "show", "-p", "MainPID", "--value", unit)); actual != "0\n" {
			t.Fatalf("retry restarted a deliberately stopped HA guest: %s", actual)
		}
	}
}

func verifyNativeGuestBoot(t *testing.T, ctx context.Context, vmID string) {
	t.Helper()
	serial, err := (&net.Dialer{}).DialContext(ctx, "unix", "/run/bbhyper-guest-"+vmID+"/serial.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer serial.Close()
	if err := serial.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(io.LimitReader(serial, 8192))
	for {
		frame, err := reader.ReadString('!')
		if err != nil {
			t.Fatalf("the original disk did not boot: %v", err)
		}
		if frame == "BBH!" {
			return
		}
	}
}

func captureClusterRecoveryArchive(t *testing.T, run func(string, ...string) []byte,
	compute, directory, source, vm string, machine map[string]any) []string {
	t.Helper()
	config := filepath.Join(directory, "original")
	agent := filepath.Join(directory, "original-agent")
	for _, dir := range []string{filepath.Join(config, "vms"), agent} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeQuorumFixture(t, filepath.Join(config, "vms", vm+".json"), quorumFixtureJSON(t, machine))
	writeQuorumFixture(t, filepath.Join(config, "compute-only"), nil)
	writeQuorumFixture(t, filepath.Join(config, "version"), []byte("BBHyper 0.1.0\n"))
	writeQuorumFixture(t, filepath.Join(agent, "agent-id"), []byte(source+"\n"))
	key, archive := filepath.Join(directory, "identity"), filepath.Join(directory, "archive.age")
	recipient := strings.TrimSpace(string(run(compute, "backup", "offsite-keygen", "--file", key)))
	output := run("unshare", "--mount", "--propagation", "private", "bash", "-ec",
		`mount --bind "$1" /etc/bbhyper
mount --bind "$2" /etc/bbhyper-agent
shift 2
exec "$@"`, "archived-cluster-fixture", config, agent, compute, "metadata", "capture", "--output", archive, "--recipient", recipient)
	var receipt struct {
		Node   string
		SHA256 string
	}
	if err := json.Unmarshal(output, &receipt); err != nil || receipt.Node != source || len(receipt.SHA256) != 64 {
		t.Fatalf("capture from original cluster host: %+v, %v", receipt, err)
	}
	return []string{"metadata", "recover-vm", "--input", archive, "--sha256", receipt.SHA256,
		"--identity-file", key, "--vm", vm, "--source-node", source}
}

func installNativeHATimerFixture(t *testing.T, timer, service string) {
	t.Helper()
	for _, name := range []string{timer, service} {
		path := filepath.Join("/etc/systemd/system", name)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("HA activation fixture requires an unused unit path %s: %v", path, err)
		}
		t.Cleanup(func() {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("remove disposable HA unit: %v", err)
			}
		})
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if output, err := exec.CommandContext(cleanup, "systemctl", "disable", "--now", timer).CombinedOutput(); err != nil {
			t.Errorf("disable disposable HA timer: %v: %s", err, output)
		}
		if output, err := exec.CommandContext(cleanup, "systemctl", "stop", service).CombinedOutput(); err != nil {
			t.Errorf("stop disposable HA worker: %v: %s", err, output)
		}
	})
}

func waitForNativeHAStart(t *testing.T, ctx context.Context, store *OwnershipStore, vm VM, service string) Ownership {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for {
		current, err := store.Observe(ctx, vm)
		if err != nil {
			t.Fatal(err)
		}
		if current.HAStartConfirmed {
			return current
		}
		if time.Now().After(deadline) {
			journal, _ := exec.CommandContext(ctx, "journalctl", "--no-pager", "-n", "25", "-u", service).CombinedOutput()
			t.Fatalf("the host worker did not confirm the VM start: %s", journal)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func prepareNativeHARecovery(t *testing.T, ctx context.Context, store *OwnershipStore, admin *clientv3.Client,
	cert tls.Certificate, move Handoff, revision string, volume storage.VMVolumeRef, duringFence func(context.Context) error,
) (clientv3.LeaseID, *atomic.Int64) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	enableMembershipAuthorization(t, admin)
	const role = "ha-fixture-writer"
	_, err := admin.RoleAdd(ctx, role)
	check(err)
	vm := move.Previous.VM
	for _, root := range []string{haProtectionPrefix, hostPresencePrefix, haReadinessPrefix} {
		key := root + vm.ClusterID + "/"
		_, err = admin.RoleGrantPermission(ctx, role, key, clientv3.GetPrefixRangeEnd(key), clientv3.PermissionType(clientv3.PermRead))
		check(err)
	}
	_, err = admin.RoleGrantPermission(ctx, role, vm.key(), "", clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	ownReadiness := haReadinessPrefix + vm.ClusterID + "/" + move.Destination.NodeID + "/"
	_, err = admin.RoleGrantPermission(ctx, role, ownReadiness, clientv3.GetPrefixRangeEnd(ownReadiness), clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	ownEvents := haEventPrefix + vm.ClusterID + "/" + move.Destination.NodeID + "/"
	_, err = admin.RoleGrantPermission(ctx, role, ownEvents, clientv3.GetPrefixRangeEnd(ownEvents), clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	_, err = admin.UserGrantRole(ctx, move.Destination.NodeID, role)
	check(err)
	private, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	check(err)
	defer clear(private)
	writeQuorumFixture(t, filepath.Join(hostQuorumObserverDir, "client-key.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
	writeQuorumFixture(t, filepath.Join(hostQuorumObserverDir, "client.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))

	publish := func(node NodeBoot) clientv3.LeaseID {
		t.Helper()
		lease, err := admin.Grant(ctx, 90)
		check(err)
		_, err = admin.Put(ctx, hostPresenceKey(vm.ClusterID, node.NodeID),
			string(quorumFixtureJSON(t, node)), clientv3.WithLease(lease.ID))
		check(err)
		return lease.ID
	}
	source := publish(move.Previous.Owner)
	publish(move.Destination)
	_, err = store.changeHAProtection(ctx, HAProtectionChange{
		VM: vm, OperationID: move.HAApproval,
		Plan: &HAPlan{Source: move.Previous, DefinitionRevision: revision, Volume: volume,
			DiskBytes: 1 << 30, Destinations: []string{move.Destination.NodeID}},
	})
	check(err)

	const system = "/redfish/v1/Systems/Fixture"
	const action = system + "/Actions/ComputerSystem.Reset"
	id := fixtureID(78)
	posts := new(atomic.Int64)
	bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == system:
			status := "On"
			if posts.Load() != 0 {
				status = "Off"
			}
			_ = json.NewEncoder(w).Encode(redfishSystem{Path: system, UUID: id, SystemType: "Physical",
				PowerState: status, PowerRestorePolicy: "AlwaysOff", Actions: map[string]redfishResetAction{
					"#ComputerSystem.Reset": {Target: action, ResetValues: []string{"ForceOff"}},
				}})
		case r.Method == http.MethodPost && r.URL.Path == action:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["ResetType"] != "ForceOff" {
				t.Error("unexpected physical reset", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := duringFence(r.Context()); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(bmc.Close)
	const fencing = "/etc/bbhyper/fencing"
	if _, err := os.Lstat(fencing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the HA fixture requires an unused directory %s: %v", fencing, err)
	}
	check(os.Mkdir(fencing, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(fencing) })
	node := filepath.Join(fencing, move.Previous.Owner.NodeID)
	writeQuorumFixture(t, node+".json", quorumFixtureJSON(t, redfishTarget{
		ClusterID: vm.ClusterID, Origin: bmc.URL, SystemPath: system, SystemUUID: id, Username: "fixture",
	}))
	writeQuorumFixture(t, node+"-ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bmc.Certificate().Raw}))
	writeQuorumFixture(t, node+"-password", []byte("disposable fixture password"))
	return source, posts
}

// A dedicated sector range on the disposable zvol, far from the boot sector.
const fixtureWriteOffset = 64 << 20

// Alternate slots so an unacknowledged in-flight write cannot overwrite
// the last fsynced record. This models process loss, not removal of power.
func fixtureRecordOffset(seq uint64) int64 { return fixtureWriteOffset + int64(seq%2)*4096 }

// The child can only use the parent's already verified test volume and
// acknowledgement pipe. No path or device lookup is accepted here.
func TestHAWriterChild(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_HA_WRITER_CHILD") == "guest" {
		for file, want := range map[string]string{
			"/sys/class/dmi/id/product_serial": "BBHLAB-HA",
			"/sys/class/nvme/nvme0/serial":     "BBHLAB-ZVOL",
			"/sys/block/nvme0n1/size":          "2097152",
		} {
			raw, err := os.ReadFile(file)
			if err != nil || strings.TrimSpace(string(raw)) != want {
				t.Fatal("not the disposable HA disk", file, err)
			}
		}
		disk, err := os.OpenFile("/dev/nvme0n1", os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer disk.Close()
		writeFixtureRecords(t, disk, nil)
		return
	}
	if os.Getenv("BBHYPER_TEST_HA_WRITER_CHILD") != "yes" || os.Getenv("BBHYPER_TEST_ZFS_FAILOVER") != "1" {
		t.Skip("spawned by the automatic failover fixture")
	}
	disk, ack := os.NewFile(3, "test-zvol"), os.NewFile(4, "ack")
	if disk == nil || ack == nil {
		t.Fatal("missing test handles")
	}
	info, err := ack.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatal("missing acknowledgement pipe")
	}
	if err := storage.CheckVMVolumeDevice(disk, 1<<30); err != nil {
		t.Fatal(err)
	}
	writeFixtureRecords(t, disk, ack)
}

func writeFixtureRecords(t *testing.T, disk, ack *os.File) {
	var record [4096]byte
	for seq := uint64(1); ; seq++ {
		for i := 0; i < len(record); i += 8 {
			binary.LittleEndian.PutUint64(record[i:], seq)
		}
		if _, err := disk.WriteAt(record[:], fixtureRecordOffset(seq)); err != nil {
			t.Fatal(err)
		}
		if err := disk.Sync(); err != nil {
			t.Fatal(err)
		}
		if ack == nil {
			fmt.Printf("BBH_SYNCED %d DONE\n", seq)
		} else if _, err := ack.Write(record[:8]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startFixtureWriter(t *testing.T, ctx context.Context, disk *os.File) func() (uint64, error) {
	t.Helper()
	defer disk.Close()
	if lab := os.Getenv("BBHYPER_TEST_HA_SOURCE"); lab != "" {
		return startVirtualWriter(t, ctx, disk, lab)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHAWriterChild$", "-test.timeout=4m")
	cmd.Env = append(os.Environ(), "BBHYPER_TEST_HA_WRITER_CHILD=yes")
	cmd.ExtraFiles = []*os.File{disk, w}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		r.Close()
		t.Fatal(err)
	}
	var seq uint64
	var readErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer r.Close()
		for {
			var value uint64
			if err := binary.Read(r, binary.LittleEndian, &value); err != nil {
				if err != io.EOF {
					readErr = err
				}
				return
			}
			if value != seq+1 {
				readErr = errors.New("source acknowledgement out of order")
				return
			}
			seq = value
		}
	}()
	return sync.OnceValues(func() (uint64, error) {
		// Simulate sudden source loss. No signal handler, application shutdown
		// or final successful flush can run after fencing starts.
		stopErr := cmd.Process.Kill()
		waitErr := cmd.Wait()
		<-done
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			return seq, fmt.Errorf("source writer exited before isolation: %v", waitErr)
		}
		return seq, errors.Join(stopErr, readErr)
	})
}

// Model two node identities on one disposable runner. Both use the same
// file, real QEMU service, local etcd quorum, and production compute binary.
func testRolloutHandoff(t *testing.T, ctx context.Context, compute string, store *OwnershipStore, previous Claim, target NodeBoot, run func(string, ...string) []byte, incoming, federated bool) {
	vm := previous.VM
	unit := "bbhyper-vm@" + vm.ID + ".service"
	definition := "/etc/bbhyper/vms/" + vm.ID + ".json"
	for _, path := range []string{definition, "/var/lib/bbhyper-guest-" + vm.ID, "/var/lib/private/bbhyper-guest-" + vm.ID} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fixture path already occupied: %s", path)
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("journalctl", "-u", unit, "--no-pager", "-n", "14").CombinedOutput()
			t.Log(string(logs))
		}
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "reset-failed", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		_ = os.Remove(definition)
	})
	machine := map[string]any{"version": 3, "id": vm.ID, "name": "Rolling update", "vcpus": 1, "memoryMiB": 128, "diskGiB": 1, "ownership": previous}
	homeGeneration := network.GroupRevision("builtin:1")
	localGeneration := network.GroupRevision("federation-28")
	if federated {
		if err := os.MkdirAll(network.GroupsDir, 0755); err != nil {
			t.Fatal(err)
		}
		local := network.PortGroup{VLAN: 28, Name: "Federated LAN", Generation: localGeneration}
		if err := network.PublishGroupRecord(network.GroupsDir, network.GroupRecord{PortGroup: local, Revision: localGeneration}, false); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(filepath.Join(network.GroupsDir, "28.json")) })
		machine["networkVlan"], machine["networkGeneration"] = 1, homeGeneration
	}
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	if err := os.Chmod(definition, 0644); err != nil {
		t.Fatal(err)
	}
	identity := func(node NodeBoot) { writeQuorumFixture(t, "/etc/bbhyper-agent/agent-id", []byte(node.NodeID+"\n")) }
	identity(previous.Owner)
	run(compute, "start", vm.ID)
	run("systemctl", "stop", unit)
	disk := "/var/lib/bbhyper-guest-" + vm.ID + "/disk.qcow2"
	replica := filepath.Join("/mnt/bbhyper-replicas", previous.Owner.NodeID, vm.ID)
	remote := filepath.Join(replica, "disk.qcow2")
	if !incoming {
		if _, e := os.Lstat(replica); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("occupied replica directory")
		}
		if e := os.MkdirAll(replica, 0700); e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = os.RemoveAll(replica) })
		run("cp", "--preserve=ownership,mode", "--sparse=always", disk, remote)
	}
	identity(target)
	input := map[string]any{"operation": fixtureID(76), "source": previous.Owner.NodeID, "target": target.NodeID, "vm": vm}
	command := "rollout-move"
	invoke := func(phase string, reject bool) {
		t.Helper()
		input["phase"] = phase
		cmd := exec.CommandContext(ctx, compute, command)
		cmd.Stdin = strings.NewReader(string(quorumFixtureJSON(t, input)))
		var diagnostics strings.Builder
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if reject {
			if err == nil {
				t.Fatalf("%s unexpectedly succeeded", phase)
			}
			return
		}
		if err != nil {
			t.Fatalf("%s: %v %s", phase, err, diagnostics.String())
		}
		if err = json.Unmarshal(out, &input); err != nil {
			t.Fatal(err)
		}
	}
	input["automatic"] = true
	switchCluster := func(bool) {}
	if federated {
		resident, _, _, other, _, _ := newOwnershipTestClusterWithObserver(t, os.Getenv("BBHYPER_TEST_ETCD_BINARY"))
		residentID := fixtureID(93)
		if resident.clusterID == store.clusterID {
			t.Fatal("quorums must differ")
		}
		input["destinationCluster"] = residentID
		home := "/etc/bbhyper/ownership"
		delegated := "/etc/bbhyper/federation/" + vm.ID
		if _, e := os.Lstat(delegated); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("federation path already present")
		}
		if e := os.MkdirAll(filepath.Dir(delegated), 0700); e != nil {
			t.Fatal(e)
		}
		path := filepath.Join(other, "quorum.json")
		bytes, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		var cfg hostOwnershipConfig
		if e = json.Unmarshal(bytes, &cfg); e != nil {
			t.Fatal(e)
		}
		cfg.ClusterID = residentID
		if e = os.WriteFile(path, quorumFixtureJSON(t, cfg), 0600); e != nil {
			t.Fatal(e)
		}
		mapping := map[string]any{"HomeCluster": vm.ClusterID, "LocalCluster": residentID, "VM": vm.ID, "Node": target.NodeID, "Ports": []any{map[string]any{"Slot": 0, "Home": 1, "Local": 28, "HomeGeneration": homeGeneration, "LocalGeneration": localGeneration}}}
		if e = os.WriteFile(filepath.Join(home, "mapping.json"), quorumFixtureJSON(t, mapping), 0600); e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = os.RemoveAll(delegated) })
		switchCluster = func(dest bool) {
			machine["networkVlan"], machine["networkGeneration"] = 1, homeGeneration
			if dest {
				machine["networkVlan"], machine["networkGeneration"] = 28, localGeneration
			}
			writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
			if dest {
				run("mv", home, delegated)
				run("cp", "-a", other, home)
			} else {
				if e := os.RemoveAll(home); e != nil {
					t.Fatal(e)
				}
				run("mv", delegated, home)
			}
		}
		switchCluster(true)
		input["destinationCluster"] = fixtureID(94)
		invoke("prepare", true)
		input["destinationCluster"] = residentID
		machine["networkGeneration"] = homeGeneration
		writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
		invoke("prepare", true)
		machine["networkGeneration"] = localGeneration
		writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	}
	invoke("prepare", false)
	switchCluster(false)
	if !incoming {
		// A different CPU/QEMU digest must select the ordinary handoff,
		// which still checks storage and ownership on both nodes.
		if profile, ok := input["profile"].(string); !ok || len(profile) != 64 {
			t.Fatal("missing destination profile")
		}
		input["profile"] = strings.Repeat("3", 64)
	}
	identity(previous.Owner)
	run(compute, "start", vm.ID)
	if federated {
		if err := network.EnsureLiveVMPortLocked(ctx, vm.ID, network.VMPort{VLAN: 1, Generation: homeGeneration}, false); err != nil {
			t.Fatal("source TAP", err)
		}
	}
	proof := input["challenge"]
	input["challenge"] = strings.Repeat("0", 64)
	invoke("inspect", true)
	input["challenge"] = proof
	invoke("inspect", false)
	if incoming {
		if input["live"] != true {
			t.Fatal("matching runtime did not qualify for live transfer")
		}
		run("systemctl", "stop", unit)
		identity(target)
		switchCluster(true)
		binary := os.Getenv("BBHYPER_TEST_INCOMING_BINARY")
		if !filepath.IsAbs(binary) {
			t.Fatal("missing disposable incoming test binary")
		}
		cmd := exec.CommandContext(ctx, binary, "-test.run", "^TestNativeIncomingRollout$", "-test.v", "-test.timeout", "55s")
		cmd.Dir = "../compute-engine"
		cmd.Env = append(os.Environ(), "BBHYPER_TEST_INCOMING_ROLLOUT="+string(quorumFixtureJSON(t, input)))
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil || !strings.Contains(string(out), "BBHYPER_LIVE_QUORUM_OK") {
			t.Fatal("live target", err)
		}
		if federated && !strings.Contains(string(out), "BBHYPER_CROSS_CLUSTER_LIVE_OK") {
			t.Fatal("missing cross-cluster receipt")
		}
		return
	}
	if input["live"] == true || input["automatic"] != true {
		t.Fatal("incompatible destination did not select a normal move")
	}
	// Recover the durable intent after the source has already stopped.
	run("systemctl", "stop", unit)
	invoke("release", false)
	invoke("release", false)
	if err := store.Authorize(ctx, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("old writer: %v", err)
	}
	invoke("activate", true)
	identity(target)
	invoke("activate", false)
	invoke("activate", false)
	invoke("verify", false)
	run("systemctl", "is-active", unit)
	owner, err := store.Observe(ctx, vm)
	if err != nil || owner.Claim.Owner != target || owner.Claim.Generation != previous.Generation+1 || owner.Pending != nil {
		t.Fatalf("rollout owner %+v: %v", owner, err)
	}
	// Model the two directory views by exchanging files only while both nodes
	// are stopped. The inactive primary still has the pre-failover image.
	run("systemctl", "stop", unit)
	run("qemu-io", "-f", "qcow2", "-c", "write -P 95 8M 64k", disk)
	run("qemu-io", "-r", "-f", "qcow2", "-c", "read -P 0 8M 64k", remote)
	swap := func() {
		run("mv", disk, remote+".secondary")
		run("mv", remote, disk)
		run("mv", remote+".secondary", remote)
	}
	swap()
	identity(previous.Owner)
	input = map[string]any{"operation": fixtureID(77), "source": target.NodeID, "target": previous.Owner.NodeID, "vm": vm}
	invoke("prepare", false)
	swap()
	identity(target)
	command = "replica-release"
	run("chown", "0:0", remote)
	invoke("release", true)
	if e := store.Authorize(ctx, owner.Claim); e != nil {
		t.Fatal("unreadable replica changed owner", e)
	}
	run("chown", "--reference="+disk, remote)
	challenge := input["challenge"]
	input["challenge"] = strings.Repeat("0", 64)
	invoke("release", true)
	if e := store.Authorize(ctx, owner.Claim); e != nil {
		t.Fatal("bad challenge changed owner", e)
	}
	input["challenge"] = challenge
	invoke("release", false)
	invoke("release", false)
	if e := store.Authorize(ctx, owner.Claim); !errors.Is(e, ErrOwnershipConflict) {
		t.Fatal("secondary retained write permit", e)
	}
	run("cmp", disk, remote)
	swap()
	identity(previous.Owner)
	run("qemu-io", "-r", "-f", "qcow2", "-c", "read -P 95 8M 64k", disk)
	command = "rollout-move"
	invoke("activate", false)
	invoke("verify", false)
	run("systemctl", "is-active", unit)
	final, e := store.Observe(ctx, vm)
	if e != nil || final.Pending != nil || final.Claim.Owner != previous.Owner || final.Claim.Generation != previous.Generation+2 || store.Authorize(ctx, final.Claim) != nil {
		t.Fatal("invalid primary after failback", final, e)
	}
	t.Log("BBHYPER_FAILBACK_WRITER_OK")
	{
		checkpoint := vm.ID
		if _, err := os.Lstat("/etc/bbhyper/checkpoint-start/" + vm.ID); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("existing checkpoint gate")
		}
		t.Cleanup(func() { _ = os.Remove("/etc/bbhyper/checkpoint-start/" + vm.ID) })
		periodic := "bbhyper-checkpoint@" + vm.ID
		run("systemctl", "start", periodic+".timer")
		t.Cleanup(func() { _ = exec.Command("systemctl", "stop", periodic+".timer").Run() })
		run("systemctl", "is-active", periodic+".timer")
		for range 3 {
			run("systemctl", "start", periodic+".service")
		}
		run("systemctl", "stop", periodic+".timer")
		run("systemctl", "kill", "--signal=SIGKILL", unit)
		for {
			state := strings.TrimSpace(string(run("systemctl", "show", unit, "-p", "ActiveState", "--value")))
			if state == "failed" || state == "inactive" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		run("systemctl", "reset-failed", unit)
		identity(target)
		input = map[string]any{"operation": fixtureID(79), "source": previous.Owner.NodeID, "target": target.NodeID, "vm": vm}
		invoke("prepare", false)
		identity(previous.Owner)
		invoke("release", false)
		if e := store.Authorize(ctx, final.Claim); !errors.Is(e, ErrOwnershipConflict) {
			t.Fatal("old checkpoint writer", e)
		}
		identity(target)
		input["phase"] = "activate"
		accept := exec.CommandContext(ctx, compute, "checkpoint-activate", checkpoint)
		accept.Stdin = strings.NewReader(string(quorumFixtureJSON(t, input)))
		if out, e := accept.CombinedOutput(); e != nil {
			t.Fatal("receive checkpoint", e, string(out))
		}
		var status struct {
			State string `json:"status"`
		}
		if out := run(compute, "status", vm.ID); json.Unmarshal(out, &status) != nil || status.State != "paused" {
			t.Fatalf("expected paused checkpoint, got %s", out)
		}
		run(compute, "resume", vm.ID)
		invoke("verify", false)
		run(compute, "runtime-checkpoint", "forget", vm.ID, checkpoint)
		active, e := store.Observe(ctx, vm)
		if e != nil || active.Claim.Owner != target || active.Pending != nil || store.Authorize(ctx, active.Claim) != nil {
			t.Fatal("invalid checkpoint owner", e)
		}
		t.Log("BBHYPER_CHECKPOINT_TAKEOVER_OK")
	}
}
