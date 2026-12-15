package network

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestObserveUplinkLink(t *testing.T) {
	dir := t.TempDir()
	stats := filepath.Join(dir, "statistics")
	if err := os.Mkdir(stats, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("carrier", "1\n")
	write("speed", "2500\n")
	write("duplex", "full\n")
	write("statistics/rx_bytes", "288230376151711745\n")
	write("statistics/tx_bytes", "0\n")
	var reported UplinkObservation
	observeUplinkLink(dir, &reported)
	if !reported.LinkUp || reported.SpeedMbps != 2500 || reported.Duplex != "full" ||
		reported.Traffic == nil || reported.Traffic.ReceiveBytes != 288230376151711745 ||
		reported.Traffic.SendBytes != 0 || reported.Traffic.SampledAtMillis <= 0 {
		t.Fatalf("unexpected link reading: %+v", reported)
	}
	write("speed", "-1\n")
	write("duplex", "unknown\n")
	write("statistics/tx_bytes", "unavailable\n")
	var unknown UplinkObservation
	observeUplinkLink(dir, &unknown)
	if !unknown.LinkUp || unknown.SpeedMbps != 0 || unknown.Duplex != "" || unknown.Traffic != nil {
		t.Fatalf("unavailable values were reported: %+v", unknown)
	}
}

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
	must(ip("link", "set", device.Interface, "down"))
	must(confirmUplink(ctx, device, &binding))
	_, err = run(ctx, "/usr/bin/ping", "-n", "-c", "1", "-W", "2", "-I", "bbu1.204", "192.0.2.2")
	must(err)
	if inUse, err := managedUplinkUsesVLAN(ctx, []string{device.Interface}, 204); err != nil || !inUse {
		t.Fatalf("managed trunk must reserve its VLAN: %t, %v", inUse, err)
	}
	stale := binding
	stale.Operation = "79266d21-b35a-4498-924e-ec773f730804"
	if err := changeUplink(ctx, device, &stale, nil); err == nil {
		t.Fatal("an unrecognized operation removed the uplink")
	}
	must(verifyUplink(ctx, device, &binding))
	lan := binding
	lan.Operation = stale.Operation
	lan.Untagged, lan.LANDefault = true, true
	must(changeUplink(ctx, device, &binding, &lan))
	must(confirmUplink(ctx, device, &lan))
	must(ip("address", "add", "192.0.2.1/30", "dev", "bbu1"))
	must(ip("link", "del", "bbu1.204"))
	_, err = run(ctx, "/usr/bin/ping", "-n", "-c", "1", "-W", "2", "-I", "bbu1", "192.0.2.2")
	must(err)
	if inUse, err := managedUplinkUsesVLAN(ctx, []string{device.Interface}, 204); err != nil || !inUse {
		t.Fatalf("managed access port must reserve its VLAN: %t, %v", inUse, err)
	}
	if inUse, err := managedUplinkUsesVLAN(ctx, []string{device.Interface}, 205); err != nil || inUse {
		t.Fatalf("managed access port reserved an unrelated VLAN: %t, %v", inUse, err)
	}
	must(changeUplink(ctx, device, &lan, &binding))
	must(verifyUplink(ctx, device, &binding))
	must(changeUplink(ctx, device, &binding, nil))
	must(verifyUplink(ctx, device, nil))
	t.Log("BBHYPER_GUEST_UPLINK_OVS_TRUNK_OK")
}

func TestNativeSharedTrunk(t *testing.T) {
	id := os.Getenv("BBHYPER_TEST_SHARED_GROUP")
	if id == "" {
		t.Skip("requires isolated switch namespace")
	}
	iface, err := net.InterfaceByName("bbhtrunk")
	if err != nil {
		t.Fatal(err)
	}
	device := uplinkDevice(*iface)
	binding := UplinkBinding{Operation: id, Groups: []UplinkVLAN{{VLAN: 203, Generation: GroupRevision(id)}}}
	if os.Getenv("BBHYPER_TEST_PHASE") == "before" {
		if err := changeUplink(t.Context(), device, nil, &binding); err != nil {
			t.Fatal(err)
		}
		if err := confirmUplink(t.Context(), device, &binding); err != nil {
			t.Fatal(err)
		}
	}
	if err := verifyUplink(t.Context(), device, &binding); err != nil {
		t.Fatal(err)
	}
}
