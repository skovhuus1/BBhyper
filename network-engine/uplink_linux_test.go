package network

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func TestUplinkAuxiliaryIPv6Routes(t *testing.T) {
	for _, route := range []string{"fe80::/64", "fe80::abcd", "ff00::/8"} {
		if !auxiliaryIPv6Route(route) {
			t.Errorf("expected a local IPv6 route for %s", route)
		}
	}
	for _, route := range []string{"default", "fe80::/4", "2001:db8::/64", "fd00::/16"} {
		if auxiliaryIPv6Route(route) {
			t.Errorf("a route for %s can belong to host networking", route)
		}
	}
}

func TestNativeGuestUplink(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_UPLINK") != "1" {
		t.Skip("requires a disposable Linux Open vSwitch runner")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ip := func(args ...string) error {
		_, err := run(ctx, "/usr/sbin/ip", args...)
		return err
	}
	exists, err := switchExists(ctx)
	must(err)
	if exists {
		t.Fatal("guest uplink test requires an empty disposable switch")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 6*time.Second)
		defer stop()
		_, _ = ovs(cleanup, "--if-exists", "del-br", Switch)
		_, _ = run(cleanup, "/usr/sbin/ip", "link", "del", "bbu0")
		_, _ = run(cleanup, "/usr/sbin/ip", "link", "del", "bbg0")
		_, _ = run(cleanup, "/usr/sbin/ip", "netns", "del", "bbh-uplink")
	})
	must(ip("netns", "add", "bbh-uplink"))
	must(ip("link", "add", "bbu0", "type", "veth", "peer", "name", "bbu1"))
	must(ip("link", "add", "bbg0", "type", "veth", "peer", "name", "bbg1"))
	must(ip("link", "set", "bbg1", "netns", "bbh-uplink"))
	for _, iface := range []string{"bbu1", "bbg0"} {
		must(ip("link", "set", iface, "up"))
	}
	must(ip("-n", "bbh-uplink", "address", "add", "192.0.2.2/30", "dev", "bbg1"))
	must(ip("-n", "bbh-uplink", "link", "set", "bbg1", "up"))
	must(ip("link", "add", "link", "bbu1", "name", "bbu1.204", "type", "vlan", "id", "204"))
	must(ip("address", "add", "192.0.2.1/30", "dev", "bbu1.204"))
	must(ip("link", "set", "bbu1.204", "up"))
	physical, err := net.InterfaceByName("bbu0")
	must(err)
	device := uplinkDevice(*physical)
	binding := UplinkBinding{Operation: "79266d21-b35a-4498-924e-ec773f730803",
		Groups: []UplinkVLAN{{VLAN: 204, Generation: GroupRevision("test-uplink-vlan")}}}
	if _, err := PreviewUplink(ctx, binding.Operation, UplinkChange{Interface: device.Interface, VLANs: []uint16{204}}); !errors.Is(err, ErrUplinkProtected) {
		t.Fatalf("the production preview must reject the virtual test device: %v", err)
	}
	must(changeUplink(ctx, device, nil, &binding))
	must(confirmUplink(ctx, device, &binding))
	_, err = ovs(ctx, "add-port", Switch, "bbg0", "vlan_mode=access", "tag=204")
	must(err)
	_, err = run(ctx, "/usr/bin/ping", "-n", "-c", "2", "-W", "2", "-I", "bbu1.204", "192.0.2.2")
	must(err)
	ports := []VMPort{{Slot: 0, VLAN: 204, Generation: binding.Groups[0].Generation},
		{Slot: 2, VLAN: 204, Generation: binding.Groups[0].Generation}, {Slot: 4, VLAN: 205}}
	check := func(want uint16, wantErr error) {
		t.Helper()
		if got, err := CheckVMGuestUplinks(ctx, ports); got != want || !errors.Is(err, wantErr) {
			t.Fatalf("managed uplinks = %#x, %v, want %#x, %v", got, err, want, wantErr)
		}
	}
	check(1<<0|1<<2, nil)
	ports[0].Generation = GroupRevision("reused-vlan")
	check(0, ErrGuestUplinkUnavailable)
	ports[0].Generation = binding.Groups[0].Generation
	_, err = ovs(ctx, "set", "Port", device.Interface, "trunks=[205]")
	must(err)
	check(0, ErrGuestUplinkUnavailable)
	_, err = ovs(ctx, "set", "Port", device.Interface, "trunks=[204]")
	must(err)
	must(ip("link", "set", device.Interface, "down"))
	check(0, ErrGuestUplinkUnavailable)
	must(confirmUplink(ctx, device, &binding))
	_, err = run(ctx, "/usr/bin/ping", "-n", "-c", "1", "-W", "2", "-I", "bbu1.204", "192.0.2.2")
	must(err)
	check(1<<0|1<<2, nil)
	if inUse, err := managedUplinkUsesVLAN(ctx, []string{device.Interface}, 204); err != nil || !inUse {
		t.Fatalf("managed trunk must reserve its VLAN: %t, %v", inUse, err)
	}
	stale := binding
	stale.Operation = "79266d21-b35a-4498-924e-ec773f730804"
	if err := changeUplink(ctx, device, &stale, nil); err == nil {
		t.Fatal("an unrecognized operation removed the uplink")
	}
	must(verifyUplink(ctx, device, &binding))
	must(changeUplink(ctx, device, &binding, nil))
	must(verifyUplink(ctx, device, nil))
	check(0, nil)
	t.Log("BBHYPER_GUEST_UPLINK_OVS_TRUNK_OK")
	t.Log("BBHYPER_GUEST_UPLINK_MIGRATION_HEALTH_OK")
}
