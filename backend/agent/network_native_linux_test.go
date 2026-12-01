package agent

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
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
		plan, err := provider.PlanPortGroup(ctx, id, group)
		if err != nil || plan.PortGroup != group || plan.Switch != network.Switch {
			t.Fatalf("preview local port group: %v, %v", plan, err)
		}
		if _, err := network.Group(network.GroupsDir, group.VLAN); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("preview changed the VLAN definition: %v", err)
		}
		for attempt := 0; attempt < 2; attempt++ {
			if applied, err := provider.CreatePortGroup(ctx, id, plan); err != nil || applied != plan {
				t.Fatalf("apply and retry local port group: %v, %v", applied, err)
			}
		}
		plan.Name = "A conflicting name"
		if _, err := provider.CreatePortGroup(ctx, compute.NewID(), plan); err != (VMError{"port_group_exists"}) {
			t.Fatalf("the agent overwrote a conflicting port group: %v", err)
		}
	}
	inventory, err := provider.Inventory(ctx)
	if err != nil || len(inventory.Capabilities.PortGroups) != 3 || !inventory.Capabilities.PortGroupManagement || inventory.Validate() != nil {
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
	if err := compute.Start(ctx, peer); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, peer, "BBHYPER_VLAN_READY")
	systemd(t, ctx, "stop", source)
	if err := compute.Start(ctx, source); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, source, "BBHYPER_VLAN_ISOLATED")
	t.Log("BBHYPER_GUEST_NETWORK_OK real KVM guests reached the same VLAN and stayed isolated from a different VLAN before and after VM restart")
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
