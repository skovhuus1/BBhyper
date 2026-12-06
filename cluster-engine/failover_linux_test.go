//go:build linux

package cluster

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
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
	t.Run("manual handoff", func(t *testing.T) { testNativeVMFailover(t, "manual") })
	t.Run("approved HA recovery", func(t *testing.T) { testNativeVMFailover(t, "approved") })
	t.Run("automatic HA recovery", func(t *testing.T) { testNativeVMFailover(t, "automatic") })
	t.Run("automatic HA recovery after planned restart", func(t *testing.T) { testNativeVMFailover(t, "planned-restart") })
}

func testNativeVMFailover(t *testing.T, mode string) {
	ha := mode != "manual"
	plannedRestart := mode == "planned-restart"
	automatic := mode == "automatic" || plannedRestart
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
	for _, directory := range []string{identity, ownership} {
		if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the failover fixture requires an unused directory %s: %v", directory, err)
		}
	}
	store, _, _, authority, configuration, nodeCert := newOwnershipTestClusterWithObserver(t, etcd)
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
	if ha {
		destination.NodeID = fixtureID(37) // Subject of the fixture node certificate.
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
	const additionalVLAN = 3425
	const guestUplink = "bbhhau0"
	var guestUplinkSlots uint16
	var attachGuestUplink func()
	destinationGroup := network.PortGroup{VLAN: additionalVLAN, Name: "Failover fixture", Generation: network.GroupRevision("ha-secondary")}
	groupFile := filepath.Join(network.GroupsDir, fmt.Sprintf("%d.json", additionalVLAN))
	if checkAdapters {
		guestUplinkSlots = 1 << 1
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
		run("ovs-vsctl", "--may-exist", "add-br", network.Switch, "--", "set", "Bridge", network.Switch,
			"external_ids:bbhyper-bridge=guest-v1", "fail_mode=standalone")
		run("ip", "link", "add", guestUplink, "type", "veth", "peer", "name", "bbhhau1")
		t.Cleanup(func() {
			_ = exec.Command("ovs-vsctl", "--if-exists", "del-port", network.Switch, guestUplink).Run()
			_ = exec.Command("ip", "link", "del", guestUplink).Run()
		})
		run("ip", "link", "set", "bbhhau1", "up")
		run("ip", "link", "set", guestUplink, "up")
		device, err := net.InterfaceByName(guestUplink)
		if err != nil {
			t.Fatal(err)
		}
		attachGuestUplink = func() {
			vlan := strconv.Itoa(additionalVLAN)
			run("ovs-vsctl", "--", "add-port", network.Switch, guestUplink, "--", "set", "Port", guestUplink,
				"vlan_mode=trunk", "tag=[]", "trunks="+vlan, "external_ids:bbhyper-guest-uplink="+fixtureID(1122),
				"external_ids:bbhyper-uplink-mac="+strconv.Quote(device.HardwareAddr.String()),
				"external_ids:bbhyper-uplink-groups="+strconv.Quote(vlan+":"+destinationGroup.Generation))
		}
		attachGuestUplink()
	}
	staged := quorumFixtureJSON(t, machine)
	writeQuorumFixture(t, definition, staged)
	revision := func() string {
		t.Helper()
		return strings.TrimSpace(string(run(compute, "definition-revision", vm.ID)))
	}
	before := revision()
	var restart PlannedVMRestart
	if plannedRestart {
		restart = PlannedVMRestart{Handoff: Handoff{ID: fixtureID(84), Previous: previous,
			Destination: NodeBoot{NodeID: source.NodeID, BootID: fixtureID(85)}}, Revision: before}
		// Obtain the source's new digest through the real definition codec.
		// The destination must recover from the original staged file.
		machine["ownership"] = restart.Claim()
		writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
		restart.NextRevision = revision()
		writeQuorumFixture(t, definition, staged)
	}
	if checkAdapters {
		move := Handoff{ID: fixtureID(1121), Previous: previous, Destination: destination, LiveMigration: true}
		spec := quorumFixtureJSON(t, map[string]any{
			"preparation": map[string]any{"handoff": move, "definitionRevision": before},
			"definition":  machine,
		})
		inspect := func(want string) {
			t.Helper()
			command := exec.CommandContext(ctx, compute, "vm-live-migration-inspect-destination")
			command.Stdin = bytes.NewReader(spec)
			out, err := command.CombinedOutput()
			if (want == "" && err != nil) || (want != "" && (err == nil || !strings.Contains(string(out), want))) {
				t.Logf("fixture interface: %s", run("ip", "-brief", "link", "show", "dev", guestUplink))
				t.Logf("fixture switch: %s", run("ovs-vsctl", "port-to-br", guestUplink))
				t.Logf("fixture interface id: %s", run("ovs-vsctl", "get", "Interface", guestUplink, "_uuid"))
				t.Logf("fixture port: %s", run("ovs-vsctl", "get", "Port", guestUplink, "external_ids", "vlan_mode", "tag", "trunks", "interfaces"))
				t.Fatalf("inspection expected %q: %v\n%s", want, err, out)
			}
			if err := store.Authorize(ctx, previous); err != nil || revision() != before {
				t.Fatalf("inspection altered the owner or definition: %v", err)
			}
			if _, err := os.Stat(filepath.Join(definitions, ".migration-incoming-"+vm.ID+".json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("inspection created an incoming VM record: %v", err)
			}
			if pid := strings.TrimSpace(string(run("systemctl", "show", "-p", "MainPID", "--value", unit))); pid != "0" {
				t.Fatalf("inspection started a VM with PID %s", pid)
			}
		}
		inspect("")
		run("zfs", "set", "readonly=on", volume.Dataset)
		inspect("original verified writable OpenZFS volume")
		run("zfs", "set", "readonly=off", volume.Dataset)
		groupContent, err := os.ReadFile(groupFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(groupFile); err != nil {
			t.Fatal(err)
		}
		inspect("destination port group")
		writeQuorumFixture(t, groupFile, groupContent)
		inspect("")
	}
	handoff := Handoff{ID: fixtureID(76), Previous: previous, Destination: destination}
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
	lastSource := previous
	if ha {
		handoff.HAApproval = fixtureID(77)
		client, err := newQuorumClient(configuration)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		sourceLease, posts := prepareNativeHARecovery(t, ctx, store, client, nodeCert, handoff, before, volume.Ref, guestUplinkSlots,
			func(fence context.Context) error {
				if automatic {
					return nil
				}
				out, err := exec.CommandContext(fence, "zfs", "set", "readonly=on", volume.Dataset).CombinedOutput()
				if err != nil {
					return fmt.Errorf("make the fixture disk read-only during fencing: %w: %s", err, out)
				}
				return nil
			})
		if automatic {
			if _, err := client.Revoke(ctx, sourceLease); err != nil {
				t.Fatal(err)
			}
			if out := strings.TrimSpace(string(run(compute, "cluster-ha", "run-failover"))); out != "[]" || posts.Load() != 0 {
				t.Fatalf("the automatic worker used a policy without consent: %q, posts=%d", out, posts.Load())
			}
			activeSource := publishTestLiveMigrationPresence(t, ctx, client, vm.ClusterID, source)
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
			if plannedRestart {
				var oldReady HAReadiness
				if err := json.Unmarshal(run(compute, "cluster-ha", "report-readiness", vm.ClusterID, vm.ID), &oldReady); err != nil ||
					oldReady.DefinitionRevision != before || oldReady.Destination != destination {
					t.Fatalf("the original staging could not report readiness: %+v, %v", oldReady, err)
				}
				activeSource = publishTestLiveMigrationPresence(t, ctx, client, vm.ClusterID, restart.Handoff.Destination)
				controller := LiveMigrationAuthority{scope: LiveMigrationQuorumScope{ClusterID: vm.ClusterID}, store: store}
				lastSource, err = controller.CommitPlannedVMRestart(ctx, restart)
				if err != nil || lastSource != restart.Claim() || revision() != before {
					t.Fatalf("planned restart did not preserve the staged definition: %+v, %v", lastSource, err)
				}
			}
			if out := strings.TrimSpace(string(run(compute, "cluster-ha", "run-failover"))); out != "[]" || posts.Load() != 0 {
				t.Fatalf("a live source reached automated failover: %q, posts=%d", out, posts.Load())
			}
			if _, err := client.Revoke(ctx, activeSource); err != nil {
				t.Fatal(err)
			}
			if plannedRestart {
				var placement HAPlacement
				if err := json.Unmarshal(run(compute, "cluster-ha", "placement", vm.ClusterID, vm.ID), &placement); err != nil ||
					placement.Destination != nil || posts.Load() != 0 {
					t.Fatalf("the previous boot's readiness selected a destination: %+v, %v", placement, err)
				}
			}
			installNativeHATimerFixture(t, haFailoverTimer, haFailoverService)
			run(compute, "cluster-ha", "enable-failover")
			run("systemctl", "is-active", "--quiet", haFailoverTimer)
			current := waitForNativeHAStart(t, ctx, store, vm, haFailoverService)
			if current.Fenced == nil || current.Fenced.Handoff.HAApproval != handoff.HAApproval ||
				current.Fenced.Handoff.Previous != lastSource || current.Fenced.Handoff.Destination != destination ||
				current.Claim.Generation != lastSource.Generation+1 || !current.Fenced.Handoff.HAAutomatic || posts.Load() != 1 {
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
				checkBlockedUplink := func(command []string) {
					t.Helper()
					output, err := exec.CommandContext(ctx, compute, command...).CombinedOutput()
					if err == nil || !strings.Contains(string(output), network.ErrGuestUplinkUnavailable.Error()) || posts.Load() != 0 || revision() != before {
						t.Fatalf("an unavailable guest uplink passed readiness or reached fencing: %v\n%s", err, output)
					}
					if observed, err := store.Observe(ctx, vm); err != nil || observed.Claim != previous || observed.Pending != nil {
						t.Fatalf("unavailable guest uplink changed ownership: %+v, %v", observed, err)
					}
				}
				run("ovs-vsctl", "del-port", network.Switch, guestUplink)
				checkBlockedUplink([]string{"cluster-ha", "report-readiness", vm.ClusterID, vm.ID})
				checkBlockedUplink(activateArgs)
				attachGuestUplink()
				run("ip", "link", "set", guestUplink, "down")
				checkBlockedUplink(activateArgs)
				run("ip", "link", "set", guestUplink, "up")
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
			if checkAdapters {
				legacy := HAReadiness{VM: vm, Destination: handoff.Destination, ApprovalID: handoff.HAApproval, DefinitionRevision: before}
				if err := store.recordHAReadiness(ctx, legacy, lease.ID); !errors.Is(err, ErrHAProtectionConflict) {
					t.Fatalf("readiness without the required guest uplink was accepted: %v", err)
				}
			}
			if err := store.recordHAReadiness(ctx, HAReadiness{VM: vm, Destination: old.Destination,
				ApprovalID: old.HAApproval, DefinitionRevision: before, GuestUplinkSlots: guestUplinkSlots}, lease.ID); err != nil {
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
				ready.Destination != handoff.Destination || ready.VM != vm || ready.DefinitionRevision != before || ready.GuestUplinkSlots != guestUplinkSlots {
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
			if checkAdapters {
				run("ip", "link", "set", guestUplink, "down")
				reject(network.ErrGuestUplinkUnavailable.Error(), before)
				current, err = store.Observe(ctx, vm)
				if err != nil || current.Claim != claim || current.HAStartConfirmed || posts.Load() != 1 {
					t.Fatalf("retry lost the fenced claim or started with an unavailable guest uplink: %+v, %v", current, err)
				}
				run("ip", "link", "set", guestUplink, "up")
				t.Log("BBHYPER_HA_SECONDARY_GUEST_UPLINK_GATE_OK")
			}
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
	awaitNativeFailoverGuest(t, ctx, vm.ID)
	if err := AuthorizeNodeClaim(ctx, ownership, source, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the source claim regained write access: %v", err)
	}
	if plannedRestart {
		if err := AuthorizeNodeClaim(ctx, ownership, lastSource.Owner, lastSource); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the restarted source claim regained write access: %v", err)
		}
		var adopted struct {
			Ownership Claim               `json:"ownership"`
			ZFSVolume storage.VMVolumeRef `json:"zfsVolume"`
		}
		contents, err := os.ReadFile(definition)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(contents, &adopted); err != nil || adopted.Ownership != claim || adopted.ZFSVolume != volume.Ref {
			t.Fatalf("the running guest did not adopt the original volume and final writer: %+v, %v", adopted, err)
		}
	}
	if checkAdapters {
		t.Run("reserved live migration disk", func(t *testing.T) {
			testNativeLiveMigrationDiskReceiver(t, ctx, store, configuration, compute, definitions, pool, guid, claim, revision())
		})
		t.Run("register first VM owner", func(t *testing.T) {
			testNativeVMOwnershipRegistration(t, ctx, store, configuration, compute, definitions, guid, vm.ClusterID, destination, bootSector)
		})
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
		if plannedRestart {
			t.Log("BBHYPER_HA_PLANNED_RESTART_FAILOVER_GUEST_OK")
		}
	}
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

func awaitNativeFailoverGuest(t *testing.T, ctx context.Context, vmID string) {
	t.Helper()
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var dialer net.Dialer
	for {
		serial, err := dialer.DialContext(wait, "unix", "/run/bbhyper-guest-"+vmID+"/serial.sock")
		if err == nil {
			defer serial.Close()
			deadline, _ := wait.Deadline()
			if err := serial.SetDeadline(deadline); err != nil {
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
		select {
		case <-wait.Done():
			t.Fatalf("the VM serial console did not open: %v", err)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func prepareNativeHARecovery(t *testing.T, ctx context.Context, store *OwnershipStore, admin *clientv3.Client,
	cert tls.Certificate, move Handoff, revision string, volume storage.VMVolumeRef, guestUplinkSlots uint16, duringFence func(context.Context) error,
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
			DiskBytes: 1 << 30, Destinations: []string{move.Destination.NodeID}, GuestUplinkSlots: guestUplinkSlots},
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
