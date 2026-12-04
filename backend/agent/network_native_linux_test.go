package agent

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func TestNativeGuestNetwork(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_NETWORK") != "1" {
		t.Skip("run on a disposable Linux KVM runner with Open vSwitch and the BBHyper systemd unit installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	provider := Linux{AgentID: compute.NewID(), Version: "ci"}
	for _, group := range []network.PortGroup{{VLAN: 203, Name: "Test A"}, {VLAN: 204, Name: "Test B"}} {
		id := compute.NewID()
		plan, err := provider.PlanPortGroup(ctx, id, PortGroupChange{PortGroup: group})
		if err != nil || plan.PortGroup != group || plan.Switch != network.Switch {
			t.Fatalf("preview local port group: %v, %v", plan, err)
		}
		if _, err := network.Group(network.GroupsDir, group.VLAN); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("preview changed the VLAN definition: %v", err)
		}
		for attempt := 0; attempt < 2; attempt++ {
			if applied, err := provider.ApplyPortGroup(ctx, id, plan); err != nil || applied != plan {
				t.Fatalf("apply and retry local port group: %v, %v", applied, err)
			}
		}
		plan.Name = "A conflicting name"
		if _, err := provider.ApplyPortGroup(ctx, compute.NewID(), plan); err != (VMError{"port_group_exists"}) {
			t.Fatalf("the agent overwrote a conflicting port group: %v", err)
		}
	}
	inventory, err := provider.Inventory(ctx)
	if err != nil || len(inventory.Capabilities.PortGroups) != 3 || !inventory.Capabilities.PortGroupLifecycle || inventory.Validate() != nil {
		t.Fatalf("the agent did not advertise the local guest networks: %v, %v", inventory.Capabilities.PortGroups, err)
	}
	if _, err := provider.CreateVM(ctx, compute.NewID(), VMRequest{
		Name: "Missing VLAN", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, NetworkVLAN: 205,
	}); err != (VMError{"vm_network_missing"}) {
		t.Fatalf("the agent accepted an undefined port group: %v", err)
	}

	isolated := startNetworkGuest(t, ctx, provider, "probe-isolated", 204)
	expectGuestNetworkMarker(t, ctx, isolated, "BBHYPER_VLAN_READY")
	peer := startNetworkGuest(t, ctx, provider, "probe-peer", 203)
	expectGuestNetworkMarker(t, ctx, peer, "BBHYPER_VLAN_READY")
	source := startNetworkGuest(t, ctx, provider, "probe-source", 203)
	expectGuestNetworkMarker(t, ctx, source, "BBHYPER_VLAN_ISOLATED")

	before := readNativeGroup(t, 203)
	beforePID := guestPID(t, ctx, source)
	rename := PortGroupChange{PortGroup: network.PortGroup{VLAN: 203, Name: "Renamed live VLAN"}, Action: "rename"}
	renamed := changeNativeGroup(t, ctx, provider, rename)
	after := readNativeGroup(t, 203)
	if renamed.PreviousName != before.Name || after.Name != rename.Name || before.Generation != after.Generation || guestPID(t, ctx, source) != beforePID {
		t.Fatal("rename disturbed the active guest or changed the port group's identity")
	}
	if _, err := provider.PlanPortGroup(ctx, compute.NewID(), PortGroupChange{PortGroup: network.PortGroup{VLAN: 203}, Action: "remove"}); err != (VMError{"port_group_in_use"}) {
		t.Fatalf("the agent allowed removing the running guests' port group: %v", err)
	}

	inventory, err = provider.Inventory(ctx)
	if err != nil || inventory.Validate() != nil {
		t.Fatalf("collect networked guest inventory: %v", err)
	}
	for id, vlan := range map[string]uint16{source: 203, peer: 203, isolated: 204} {
		var found bool
		for _, resource := range inventory.Resources {
			if resource.ExternalID == id && resource.Status == "running" && resource.NetworkVLAN == vlan {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("guest %s did not advertise VLAN %d in live inventory", id, vlan)
		}
	}

	systemd(t, ctx, "stop", peer)
	if _, err := os.Stat("/sys/class/net/" + network.TapName(peer)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("TAP survived the VM stop: %v", err)
	}
	output, err := exec.CommandContext(ctx, "/usr/bin/ovs-vsctl", "--timeout=3", "list-ports", network.Switch).CombinedOutput()
	if err != nil || strings.Contains(string(output), network.TapName(peer)) {
		t.Fatalf("OVS port survived the VM stop: %v, %s", err, output)
	}
	definition, err := compute.Load(compute.DefinitionsDir, peer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.EditVM(ctx, peer, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: definition.Revision(), NetworkRateOnly: true, NetworkEgressKBps: new(uint32(1250)),
	}}); err != nil {
		t.Fatalf("configure outbound limit on stopped VM: %v", err)
	}
	if err := compute.Start(ctx, peer); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, peer, "BBHYPER_VLAN_READY")
	tap := network.TapName(peer)
	rate, err := exec.CommandContext(ctx, "/usr/bin/ovs-vsctl", "--timeout=3", "get", "Interface", tap, "ingress_policing_rate").CombinedOutput()
	if err != nil || strings.TrimSpace(string(rate)) != "10000" {
		t.Fatalf("OVS did not restore the 1250 kB/s guest limit: %v %s", err, rate)
	}
	filters, err := exec.CommandContext(ctx, "/usr/sbin/tc", "filter", "show", "dev", tap, "ingress").CombinedOutput()
	if err != nil || !strings.Contains(string(filters), "police") {
		t.Fatalf("guest traffic has no kernel policer: %v %s", err, filters)
	}
	systemd(t, ctx, "stop", source)
	if err := compute.Start(ctx, source); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, source, "BBHYPER_VLAN_ISOLATED")
	testNativePortGroupRemoval(t, ctx, provider)
	t.Log("BBHYPER_GUEST_NETWORK_OK real KVM guests reached the same VLAN and stayed isolated from a different VLAN before and after VM restart")
}

func testNativePortGroupRemoval(t *testing.T, ctx context.Context, provider Linux) {
	t.Helper()
	const vlan = 205
	group := network.PortGroup{VLAN: vlan, Name: "Removal probe"}
	changeNativeGroup(t, ctx, provider, PortGroupChange{PortGroup: group})
	old := readNativeGroup(t, vlan)
	remove := PortGroupChange{PortGroup: network.PortGroup{VLAN: vlan}, Action: "remove"}
	id := compute.NewID()
	preview, err := provider.PlanPortGroup(ctx, id, remove)
	if err != nil || preview.Name != old.Name {
		t.Fatalf("preview removal: %v, %v", preview, err)
	}

	// A stopped guest created after the preview blocks the previously safe removal.
	guest := compute.NewID()
	request := VMRequest{Name: "Stopped VM in the port group", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1,
		NetworkVLAN: vlan, NetworkGeneration: old.Generation}
	if result, err := provider.CreateVM(ctx, guest, request); err != nil || result.State != "stopped" {
		t.Fatalf("create stopped guest: %v, %v", result, err)
	}
	if _, err := provider.ApplyPortGroup(ctx, id, preview); err != (VMError{"port_group_in_use"}) {
		t.Fatalf("the agent removed a port group after a stopped guest selected it: %v", err)
	}
	if err := os.Remove(filepath.Join(compute.DefinitionsDir, guest+".json")); err != nil {
		t.Fatal(err)
	}

	ovsNetworkFixture(t, ctx, "--", "add-port", network.Switch, "bbhyper-probe", "--", "set", "Port", "bbhyper-probe",
		"tag=205", "vlan_mode=access", "--", "set", "Interface", "bbhyper-probe", "type=internal")
	if _, err := provider.ApplyPortGroup(ctx, id, preview); err != (VMError{"port_group_in_use"}) {
		t.Fatalf("the agent removed a port group with an attached switch port: %v", err)
	}
	ovsNetworkFixture(t, ctx, "del-port", network.Switch, "bbhyper-probe")

	changeNativeGroup(t, ctx, provider, PortGroupChange{PortGroup: network.PortGroup{VLAN: vlan, Name: "Renamed before removal"}, Action: "rename"})
	if _, err := provider.ApplyPortGroup(ctx, id, preview); err != (VMError{"port_group_plan_changed"}) {
		t.Fatalf("a stale removal preview was accepted: %v", err)
	}
	removeID := compute.NewID()
	removal, err := provider.PlanPortGroup(ctx, removeID, remove)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, err := provider.ApplyPortGroup(ctx, removeID, removal); err != nil || got != removal {
			t.Fatalf("apply and retry removal: %v, %v", got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(network.GroupsDir, "205.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the removed group still has a public definition: %v", err)
	}
	changeNativeGroup(t, ctx, provider, PortGroupChange{PortGroup: group})
	if readNativeGroup(t, vlan).Generation == old.Generation {
		t.Fatal("reusing a VLAN inherited the old port group's identity")
	}
	if _, err := provider.ApplyPortGroup(ctx, removeID, removal); err != (VMError{"port_group_plan_changed"}) {
		t.Fatalf("replayed removal touched the reused VLAN: %v", err)
	}
	if _, err := provider.CreateVM(ctx, compute.NewID(), request); err != (VMError{"port_group_plan_changed"}) {
		t.Fatalf("a queued create with the old generation used the reused VLAN: %v", err)
	}
	request.NetworkGeneration = ""
	if _, err := provider.CreateVM(ctx, compute.NewID(), request); err != (VMError{"port_group_plan_changed"}) {
		t.Fatalf("a legacy unbound request used the reused VLAN: %v", err)
	}
	t.Log("BBHYPER_PORT_GROUP_LIFECYCLE_OK rename continuity, guarded removal, replay and VLAN reuse")
}

func changeNativeGroup(t *testing.T, ctx context.Context, provider Linux, change PortGroupChange) PortGroupPlan {
	t.Helper()
	id := compute.NewID()
	plan, err := provider.PlanPortGroup(ctx, id, change)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := provider.ApplyPortGroup(ctx, id, plan); err != nil || got != plan {
		t.Fatalf("apply port group change: %v, %v", got, err)
	}
	return plan
}

func readNativeGroup(t *testing.T, vlan uint16) network.PortGroup {
	t.Helper()
	group, err := network.Group(network.GroupsDir, vlan)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func ovsNetworkFixture(t *testing.T, ctx context.Context, args ...string) {
	t.Helper()
	output, err := exec.CommandContext(ctx, "/usr/bin/ovs-vsctl", append([]string{"--timeout=3"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("OVS fixture: %v, %s", err, output)
	}
}

func guestPID(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "-p", "MainPID", "--value", guestUnit(id)).Output()
	pid := strings.TrimSpace(string(output))
	if err != nil || pid == "" || pid == "0" {
		t.Fatalf("read live guest PID: %q, %v", pid, err)
	}
	return pid
}

func startNetworkGuest(t *testing.T, ctx context.Context, provider Linux, name string, vlan uint16) string {
	t.Helper()
	id := compute.NewID()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if t.Failed() {
			log, _ := exec.CommandContext(cleanup, "/usr/bin/journalctl", "--no-pager", "-u", guestUnit(id), "-n", "50").Output()
			t.Log(string(log))
		}
		systemd(t, cleanup, "stop", id)
	})
	result, err := provider.CreateVM(ctx, id, VMRequest{
		Name: name, VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, ISO: name + ".iso", Start: true, NetworkVLAN: vlan,
		NetworkGeneration: readNativeGroup(t, vlan).Generation,
	})
	if err != nil || result != (VMResult{ID: id, State: "running"}) {
		t.Fatalf("start guest %s: %v, %v", name, result, err)
	}
	return id
}

func guestUnit(id string) string { return "bbhyper-vm@" + id + ".service" }

func systemd(t *testing.T, ctx context.Context, action, id string) {
	t.Helper()
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", action, guestUnit(id)).CombinedOutput()
	if err != nil {
		t.Errorf("systemctl %s guest %s: %v, %s", action, id, err, output)
	}
}

func expectGuestNetworkMarker(t *testing.T, ctx context.Context, id, wanted string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	socket := "/run/bbhyper-guest-" + id + "/serial.sock"
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if strings.HasPrefix(line, "BBHYPER_VLAN_") {
			if line != wanted {
				t.Fatalf("guest %s reported %s, expected %s", id, line, wanted)
			}
			return
		}
		t.Logf("%s serial: %s", id, line)
	}
	t.Fatalf("guest %s did not report %s: %v", id, wanted, lines.Err())
}
