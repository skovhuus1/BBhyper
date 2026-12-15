package agent

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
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
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
	defer cancel()
	provider := Linux{AgentID: compute.NewID(), Version: "ci"}
	for _, group := range []network.PortGroup{{VLAN: 203, Name: "Test A"}, {VLAN: 204, Name: "Test B"}} {
		id := compute.NewID()
		shared := group.VLAN == 204
		plan, err := provider.PlanPortGroup(ctx, id, PortGroupChange{PortGroup: group, Shared: shared})
		if err != nil || plan.PortGroup != group || plan.Switch != network.Switch || plan.Shared != shared {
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
		_, err = provider.ApplyPortGroup(ctx, compute.NewID(), plan)
		if shared && err != (VMError{"port_group_exists"}) || !shared && err != nil {
			t.Fatalf("unexpected replay of VLAN %d from a different operation: %v", group.VLAN, err)
		}
		if readNativeGroup(t, group.VLAN).Generation != network.GroupRevision(id) {
			t.Fatalf("another operation changed the identity of VLAN %d", group.VLAN)
		}
		plan.Name = "A conflicting name"
		if _, err := provider.ApplyPortGroup(ctx, compute.NewID(), plan); err != (VMError{"port_group_exists"}) {
			t.Fatalf("the agent overwrote a conflicting port group: %v", err)
		}
	}
	inventory, err := provider.Inventory(ctx)
	if err != nil || len(inventory.Capabilities.PortGroups) != 3 || !inventory.Capabilities.PortGroupLifecycle ||
		!inventory.Capabilities.SharedPortGroups || inventory.Validate() != nil {
		t.Fatalf("the agent did not advertise the local guest networks: %v, %v", inventory.Capabilities.PortGroups, err)
	}
	t.Log("BBHYPER_SHARED_PORT_GROUP_IDENTITY_OK")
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
	if os.Getenv("BBHYPER_TEST_GUEST_POLICY") == "1" {
		testNativeVIFPolicy(t, ctx, provider, peer)
	}
	if os.Getenv("BBHYPER_TEST_NIC_MODELS") == "1" {
		testNativeVIFModels(t, ctx, provider, peer, source)
	}
	systemd(t, ctx, "stop", source)
	if err := compute.Start(ctx, source); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, source, "BBHYPER_VLAN_ISOLATED")
	testNativePortGroupRemoval(t, ctx, provider)
	if os.Getenv("BBHYPER_TEST_MULTIPLE_NICS") == "1" {
		testNativeMultipleNetworkAdapters(t, ctx, provider)
		if os.Getenv("BBHYPER_TEST_HOTPLUG") == "1" {
			testNativeNetworkHotplug(t, ctx, provider)
		}
	}
	t.Log("BBHYPER_GUEST_NETWORK_OK real KVM guests reached the same VLAN and stayed isolated from a different VLAN before and after VM restart")
}

func testNativeMultipleNetworkAdapters(t *testing.T, ctx context.Context, provider Linux) {
	t.Helper()
	secondaryPeer := startNetworkGuest(t, ctx, provider, "probe-secondary", 204)
	expectGuestNetworkMarker(t, ctx, secondaryPeer, "BBHYPER_VLAN_READY")
	vm := createNetworkGuest(t, ctx, provider, "probe-dual", 203, false)
	before, err := compute.Load(compute.DefinitionsDir, vm)
	if err != nil {
		t.Fatal(err)
	}
	generation := readNativeGroup(t, 204).Generation
	extra, err := compute.NewVMAdditionalNetworkAdapters([]compute.VMNetworkAdapter{{VMPort: network.VMPort{
		Slot: 1, VLAN: 204, Generation: generation,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: before.Revision(), AdditionalNetworkAdapters: &extra,
	}}
	edit, err := provider.EditVM(ctx, vm, request)
	if err != nil {
		t.Fatalf("attach additional NIC: %v", err)
	}
	replayed, err := provider.EditVM(ctx, vm, request)
	if err != nil || replayed != edit {
		t.Fatalf("replay additional NIC operation: %v, %v", replayed, err)
	}
	verifyPolicy := os.Getenv("BBHYPER_TEST_GUEST_POLICY") == "1"
	var policy network.GuestPolicy
	if verifyPolicy {
		policy.Priority = "high"
		policy.Addresses[0] = netip.MustParseAddr("10.77.0.2")
		policy.Rules[0] = network.GuestRule{Direction: "out", Action: "drop", Protocol: "tcp", Port: 9999}
		edit, err = provider.EditVM(ctx, vm, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
			Revision: edit.Revision, NetworkAdapterSlot: 1, NetworkRateOnly: true, NetworkEgressKBps: new(uint32(512)),
		}})
		if err != nil {
			t.Fatalf("set the additional adapter rate: %v", err)
		}
		edit, err = provider.EditVM(ctx, vm, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
			Revision: edit.Revision, NetworkAdapterSlot: 1, NetworkPolicyOnly: true, GuestPolicy: &policy,
		}})
		if err != nil {
			t.Fatalf("set the additional adapter traffic policy: %v", err)
		}
	}
	primary := network.TapName(vm)
	secondaryID := network.VMPortID(vm, 1)
	secondary := network.TapName(secondaryID)
	ip := func(arguments ...string) error {
		output, err := exec.CommandContext(ctx, "/usr/sbin/ip", arguments...).CombinedOutput()
		if err != nil {
			t.Logf("ip %v: %s", arguments, output)
		}
		return err
	}
	if err := ip("tuntap", "add", "dev", secondary, "mode", "tap"); err != nil {
		t.Fatal(err)
	}
	collisionActive := true
	defer func() {
		if collisionActive {
			_ = ip("tuntap", "del", "dev", secondary, "mode", "tap")
		}
	}()
	if err := compute.Start(ctx, vm); err == nil {
		t.Fatal("VM started even though the second TAP name was occupied")
	}
	if _, err := os.Stat("/sys/class/net/" + primary); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first TAP survived partial network setup: %v", err)
	}
	if err := ip("tuntap", "del", "dev", secondary, "mode", "tap"); err != nil {
		t.Fatal(err)
	}
	collisionActive = false
	for attempt := 0; attempt < 2; attempt++ {
		if err := compute.Start(ctx, vm); err != nil {
			t.Fatal(err)
		}
		expectGuestNetworkMarker(t, ctx, vm, "BBHYPER_TWO_VIFS_READY")
		for tap, vlan := range map[string]string{primary: "203", secondary: "204"} {
			tag, err := exec.CommandContext(ctx, "/usr/bin/ovs-vsctl", "--timeout=3", "get", "Port", tap, "tag").CombinedOutput()
			if err != nil || strings.TrimSpace(string(tag)) != vlan {
				t.Fatalf("unexpected VLAN for %s: %q, %v", tap, tag, err)
			}
		}
		if verifyPolicy {
			for tap, limit := range map[string]string{primary: "0", secondary: "4096"} {
				rate, err := exec.CommandContext(ctx, "/usr/bin/ovs-vsctl", "--timeout=3", "get", "Interface", tap, "ingress_policing_rate").CombinedOutput()
				if err != nil || strings.TrimSpace(string(rate)) != limit {
					t.Fatalf("unexpected rate limit for %s: %q, %v", tap, rate, err)
				}
			}
		}
		inventory, err := provider.Inventory(ctx)
		if err != nil || inventory.Validate() != nil {
			t.Fatalf("read inventory with multiple NICs: %v", err)
		}
		found := false
		for _, resource := range inventory.Resources {
			if resource.ExternalID == vm {
				found = resource.NetworkVLAN == 203 && len(resource.AdditionalNetworkAdapters) == 1 &&
					resource.AdditionalNetworkAdapters[0].VLAN == 204 && resource.AdditionalNetworkAdapters[0].MACAddress == network.MAC(secondaryID)
				if found && verifyPolicy {
					adapter := resource.AdditionalNetworkAdapters[0]
					if adapter.PolicyActive == nil || !*adapter.PolicyActive || adapter.Policy != policy ||
						adapter.EgressKBps != 512 || resource.GuestPolicy != (network.GuestPolicy{}) {
						t.Fatalf("the extra adapter policy is not active on the intended port: %+v", adapter)
					}
				}
				break
			}
		}
		if !found {
			t.Fatal("the additional NIC was missing in live inventory")
		}
		systemd(t, ctx, "stop", vm)
		for _, tap := range []string{primary, secondary} {
			if _, err := os.Stat("/sys/class/net/" + tap); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("TAP %s survived VM stop: %v", tap, err)
			}
		}
	}
	request.OperationID, request.Revision = compute.NewID(), edit.Revision
	request.AdditionalNetworkAdapters = new(compute.VMAdditionalNetworkAdapters)
	if _, err := provider.EditVM(ctx, vm, request); err != nil {
		t.Fatalf("detach additional adapter: %v", err)
	}
	after, err := compute.Load(compute.DefinitionsDir, vm)
	if err != nil || after.AdditionalNetworkAdapters != "" || after.NetworkVLAN != before.NetworkVLAN || after.NetworkGeneration != before.NetworkGeneration {
		t.Fatalf("detach did not preserve the primary NIC: %+v, %v", after, err)
	}
	if verifyPolicy {
		t.Log("BBHYPER_MULTIPLE_VM_NETWORK_POLICIES_OK")
	}
	t.Log("BBHYPER_MULTIPLE_VM_NETWORK_ADAPTERS_OK")
}

func testNativeNetworkHotplug(t *testing.T, ctx context.Context, provider Linux) {
	t.Helper()
	id := startNetworkGuest(t, ctx, provider, "probe-hotplug", 203)
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_HOTPLUG_WAITING")
	before, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil {
		t.Fatal(err)
	}
	port := network.VMPort{Slot: 1, VLAN: 204, Generation: readNativeGroup(t, 204).Generation}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: before.Revision(), LiveNetworkAdapter: &port}}
	if _, err := provider.EditVM(ctx, id, request); err != (VMError{Code: "vm_network_hotplug_unsupported"}) {
		t.Fatalf("the old layout did not reject hotplug: %v", err)
	}
	systemd(t, ctx, "stop", id)
	layout, err := provider.EditVM(ctx, id, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: before.Revision(), NetworkHotplug: new(bool(true)),
	}})
	if err != nil {
		t.Fatalf("prepare the stopped VM for network hotplug: %v", err)
	}
	if err := compute.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_HOTPLUG_WAITING")
	pid := guestPID(t, ctx, id)
	request.Revision = layout.Revision
	result, err := provider.EditVM(ctx, id, request)
	if err != nil {
		t.Fatalf("attach a VirtIO NIC to the running VM: %v", err)
	}
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_TWO_VIFS_READY")
	if observed := guestPID(t, ctx, id); observed != pid {
		t.Fatalf("QEMU restarted while attaching the network: %s != %s", observed, pid)
	}
	replayed, err := provider.EditVM(ctx, id, request)
	if err != nil || replayed != result {
		t.Fatalf("replay live attachment: %+v, %v", replayed, err)
	}
	definition, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil || definition.Revision() != result.Revision || len(definition.NetworkAdapters()) != 2 {
		t.Fatalf("read saved network adapters: %+v, %v", definition, err)
	}
	systemd(t, ctx, "stop", id)
	if err := compute.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_TWO_VIFS_READY")
	if replayed, err := provider.EditVM(ctx, id, request); err != nil || replayed != result {
		t.Fatalf("confirm the saved port after restart: %+v, %v", replayed, err)
	}
	t.Log("BBHYPER_VM_LIVE_NETWORK_OK two live VLANs survived replay and restart")
}

func testNativeVIFModels(t *testing.T, ctx context.Context, provider Linux, peer, source string) {
	t.Helper()
	for _, model := range []compute.VMNICModel{compute.NICE1000, compute.NICE1000E, compute.NICRTL8139, ""} {
		systemd(t, ctx, "stop", source)
		systemd(t, ctx, "stop", peer)
		def, err := compute.Load(compute.DefinitionsDir, peer)
		if err != nil {
			t.Fatal(err)
		}
		_, err = provider.EditVM(ctx, peer, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
			Revision: def.Revision(), Name: def.Name, VCPUs: def.VCPUs, MemoryMiB: def.MemoryMiB,
			NetworkVLAN: def.NetworkVLAN, NetworkGeneration: def.NetworkGeneration, NICModel: &model,
		}})
		if err != nil {
			t.Fatalf("set virtual network adapter %s: %v", model.Effective(), err)
		}
		if err := compute.Start(ctx, peer); err != nil {
			t.Fatalf("boot guest with %s: %v", model.Effective(), err)
		}
		expectGuestNetworkMarker(t, ctx, peer, "BBHYPER_VLAN_READY")
		if err := compute.Start(ctx, source); err != nil {
			t.Fatal(err)
		}
		expectGuestNetworkMarker(t, ctx, source, "BBHYPER_VLAN_ISOLATED")
		t.Logf("%s carried the expected VLAN traffic", model.Effective())
	}
}

func testNativeVIFPolicy(t *testing.T, ctx context.Context, provider Linux, id string) {
	t.Helper()
	systemd(t, ctx, "stop", id)
	definition, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil {
		t.Fatal(err)
	}
	policy := network.GuestPolicy{
		Addresses: network.GuestAddresses{netip.MustParseAddr("10.76.0.3")},
		Rules:     network.GuestRules{{Direction: "out", Action: "drop", Protocol: "udp", Port: 5300}},
	}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: definition.Revision(), NetworkPolicyOnly: true, GuestPolicy: &policy,
	}}
	edit, err := provider.EditVM(ctx, id, request)
	if err != nil {
		t.Fatalf("set stopped VM policy: %v", err)
	}
	cpu := compute.CPUPolicy{Weight: 250, QuotaPercent: 75}
	edit, err = provider.EditVM(ctx, id, VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: edit.Revision, Name: definition.Name, VCPUs: definition.VCPUs, MemoryMiB: definition.MemoryMiB,
		NetworkVLAN: definition.NetworkVLAN, NetworkGeneration: definition.NetworkGeneration, CPUPolicy: &cpu,
	}})
	if err != nil {
		t.Fatalf("set CPU policy without replacing the network policy: %v", err)
	}
	if err := compute.Start(ctx, id); err != nil {
		t.Fatalf("start the restricted VM: %v", err)
	}
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_VLAN_READY")
	snapshot, err := provider.Inventory(ctx)
	if err != nil || snapshot.Validate() != nil || !snapshot.Capabilities.VMGuestPolicy {
		t.Fatalf("collect the VM network policy: %v", err)
	}
	var active bool
	for _, resource := range snapshot.Resources {
		if resource.ExternalID == id && resource.GuestPolicy == policy && resource.CPUPolicy == cpu && resource.GuestPolicyActive != nil {
			active = *resource.GuestPolicyActive
		}
	}
	if !active {
		t.Fatal("the recorded policies were missing or the traffic policy was inactive on the VM TAP")
	}
	unit := "bbhyper-vm@" + id + ".service"
	group, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ControlGroup", "--value", unit).Output()
	if err != nil || filepath.Base(strings.TrimSpace(string(group))) != unit {
		t.Fatalf("locate the VM CPU control group: %s, %v", group, err)
	}
	weight, weightErr := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(group)), "cpu.weight"))
	quota, quotaErr := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(group)), "cpu.max"))
	if weightErr != nil || quotaErr != nil || strings.TrimSpace(string(weight)) != "250" || strings.TrimSpace(string(quota)) != "75000 100000" {
		t.Fatalf("the running VM has unexpected CPU limits: %q, %q, %v, %v", weight, quota, weightErr, quotaErr)
	}
	request.OperationID, request.Revision, request.GuestPolicy = compute.NewID(), edit.Revision, new(network.GuestPolicy)
	if _, err := provider.EditVM(ctx, id, request); err != (VMError{"vm_edit_active"}) {
		t.Fatalf("the agent changed a running VM policy: %v", err)
	}
	systemd(t, ctx, "stop", id)
	if network.GuestPolicyObserved(ctx, id, policy) {
		t.Fatal("the guest policy survived TAP cleanup")
	}
	if _, err := provider.EditVM(ctx, id, request); err != nil {
		t.Fatalf("clear a stopped VM policy: %v", err)
	}
	if err := compute.Start(ctx, id); err != nil {
		t.Fatalf("restart the unrestricted guest: %v", err)
	}
	expectGuestNetworkMarker(t, ctx, id, "BBHYPER_VLAN_READY")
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
	return createNetworkGuest(t, ctx, provider, name, vlan, true)
}

func createNetworkGuest(t *testing.T, ctx context.Context, provider Linux, name string, vlan uint16, start bool) string {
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
		Name: name, VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, ISO: name + ".iso", Start: start, NetworkVLAN: vlan,
		NetworkGeneration: readNativeGroup(t, vlan).Generation,
	})
	state := "stopped"
	if start {
		state = "running"
	}
	if err != nil || result != (VMResult{ID: id, State: state}) {
		t.Fatalf("create guest %s: %v, %v", name, result, err)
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
		if line == "BBHYPER_HOTPLUG_WAITING" && wanted == line {
			return
		}
		if strings.HasPrefix(line, "BBHYPER_VLAN_") || strings.HasPrefix(line, "BBHYPER_TWO_VIFS_") {
			// A kernel driver can report link state on the same serial line.
			marker, _, _ := strings.Cut(line, "[")
			if strings.TrimSpace(marker) != wanted {
				t.Fatalf("guest %s reported %s, expected %s", id, line, wanted)
			}
			return
		}
		t.Logf("%s serial: %s", id, line)
	}
	t.Fatalf("guest %s did not report %s: %v", id, wanted, lines.Err())
}

func TestNativeSharedGroup(t *testing.T) {
	id := os.Getenv("BBHYPER_TEST_SHARED_GROUP")
	if id == "" {
		t.Skip("requires isolated switch namespace")
	}
	group := network.PortGroup{VLAN: 203, Name: "Linked guests"}
	if os.Getenv("BBHYPER_TEST_PHASE") == "create" {
		provider := Linux{AgentID: compute.NewID(), Version: "ci"}
		plan, err := provider.PlanPortGroup(t.Context(), id, PortGroupChange{PortGroup: group, Shared: true})
		if err != nil || !plan.Shared || plan.Switch != network.Switch {
			t.Fatalf("shared preview: %+v %v", plan, err)
		}
		for range 2 {
			if _, err := provider.ApplyPortGroup(t.Context(), id, plan); err != nil {
				t.Fatal(err)
			}
		}
	}
	group.Generation = network.GroupRevision(id)
	if current := readNativeGroup(t, 203); current != group {
		t.Fatalf("unexpected shared network: %+v", current)
	}
}
