package network

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeGuestPolicyTransaction(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_POLICY") != "1" {
		t.Skip("requires a disposable network namespace with nftables")
	}
	ctx := t.Context()
	const id = "a1600a06-6135-4635-82d0-76e69eca7cf2"
	tap := TapName(id)
	if _, err := run(ctx, "/usr/sbin/ip", "link", "add", tap, "type", "veth", "peer", "name", "bbh-peer"); err != nil {
		t.Fatal(err)
	}
	policy := GuestPolicy{
		Addresses: GuestAddresses{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10"), netip.MustParseAddr("fe80::10")},
		Rules: GuestRules{
			{Direction: "in", Action: "allow", Protocol: "tcp", Peer: netip.MustParsePrefix("192.0.2.0/24"), Port: 8080},
			{Direction: "in", Action: "drop", Protocol: "any"},
			{Direction: "out", Action: "drop", Protocol: "udp", Peer: netip.MustParsePrefix("2001:db8::/32"), Port: 5353},
		},
	}
	if err := applyGuestPolicy(ctx, id, tap, policy); err != nil {
		live, _ := run(ctx, nftCommand, "-j", "list", "table", "netdev", guestPolicyTable(id))
		t.Fatalf("%v\nscript:\n%s\ninstalled:\n%s", err, guestPolicyScript(id, tap, policy), live)
	}
	if err := verifyNetdevChainDevice(ctx, guestPolicyTable(id), "guest_out", tap, unix.NF_NETDEV_INGRESS); err != nil {
		t.Fatalf("read the netdev hook binding from the kernel: %v", err)
	}
	if err := verifyNetdevChainDevice(ctx, guestPolicyTable(id), "guest_out", "bbh-peer", unix.NF_NETDEV_INGRESS); err == nil {
		t.Fatal("kernel verification accepted the wrong device")
	}
	invalid := policy
	invalid.Rules[0].Port, invalid.Rules[0].Protocol = 80, "invalid"
	if err := applyGuestPolicy(ctx, id, tap, invalid); err == nil || !GuestPolicyObserved(ctx, id, policy) {
		t.Fatalf("invalid replacement damaged the prior policy: %v", err)
	}
	if err := applyGuestPolicy(ctx, id, tap, GuestPolicy{}); err != nil || GuestPolicyObserved(ctx, id, policy) {
		t.Fatalf("policy was not removed: %v", err)
	}
}

func TestNativeGuestPolicyTraffic(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_POLICY") != "1" {
		t.Skip("requires a disposable Open vSwitch and network namespace")
	}
	ctx := t.Context()
	const id = "40e92caa-abbe-4b25-8f12-20a841b35080"
	const peerNamespace = "bbh-policy-fixture"
	const bridge = "bbh-policy-sw0"
	tap := TapName(id)
	peer := "bbh-policy-peer"
	must := func(command string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, command, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", command, args, err, output)
		}
	}
	ip := func(args ...string) { t.Helper(); must("/usr/sbin/ip", args...) }
	guest := func(args ...string) { t.Helper(); ip(append([]string{"-n", peerNamespace}, args...)...) }
	ip("netns", "add", peerNamespace)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_, _ = ovs(cleanup, "--if-exists", "del-br", bridge)
		_, _ = run(cleanup, "/usr/sbin/ip", "netns", "delete", peerNamespace)
	})
	must("/usr/bin/ovs-vsctl", "--timeout=3", "add-br", bridge)
	ip("link", "add", tap, "type", "veth", "peer", "name", peer)
	ip("link", "set", peer, "netns", peerNamespace)
	ip("link", "set", bridge, "up")
	ip("link", "set", tap, "up")
	must("/usr/bin/ovs-vsctl", "--timeout=3", "add-port", bridge, tap)
	ip("addr", "add", "192.0.2.1/24", "dev", bridge)
	ip("addr", "add", "192.0.2.2/24", "dev", bridge)
	ip("-6", "addr", "add", "2001:db8::1/64", "dev", bridge, "nodad")
	guest("link", "set", peer, "address", MAC(id), "addrgenmode", "none", "up")
	guest("addr", "add", "192.0.2.10/24", "dev", peer)
	guest("addr", "add", "192.0.2.11/24", "dev", peer)
	guest("-6", "addr", "add", "2001:db8::10/64", "dev", peer, "nodad")
	guest("-6", "addr", "add", "2001:db8::11/64", "dev", peer, "nodad")
	guest("-6", "addr", "add", "fe80::10/64", "dev", peer, "nodad")
	policy := GuestPolicy{
		Addresses: GuestAddresses{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10"), netip.MustParseAddr("fe80::10")},
		Rules: GuestRules{
			{Direction: "in", Action: "allow", Protocol: "any", Peer: netip.MustParsePrefix("192.0.2.1/32")},
			{Direction: "in", Action: "drop", Protocol: "any", Peer: netip.MustParsePrefix("192.0.2.0/24")},
		},
	}
	if err := applyGuestPolicy(ctx, id, tap, policy); err != nil {
		t.Fatal(err)
	}
	probe := func(fromGuest bool, source, target string, allowed bool) {
		t.Helper()
		command := "/usr/bin/ping"
		args := []string{"-n", "-c", "1", "-W", "1", "-I", source, target}
		if fromGuest {
			args = append([]string{"netns", "exec", peerNamespace, command}, args...)
			command = "/usr/sbin/ip"
		}
		output, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
		var failure *exec.ExitError
		if allowed && err != nil || !allowed && (!errors.As(err, &failure) || failure.ExitCode() != 1) {
			t.Fatalf("ping %s → %s allowed=%t: %v: %s", source, target, allowed, err, output)
		}
	}
	probe(true, "192.0.2.10", "192.0.2.1", true)
	probe(true, "2001:db8::10", "2001:db8::1", true)
	probe(true, "192.0.2.11", "192.0.2.1", false)
	probe(true, "2001:db8::11", "2001:db8::1", false)
	probe(false, "192.0.2.1", "192.0.2.10", true)
	probe(false, "192.0.2.2", "192.0.2.10", false)

	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	port := receiver.LocalAddr().(*net.UDPAddr).Port
	datagram := func(allowed bool) {
		t.Helper()
		if err := receiver.SetReadDeadline(time.Now().Add(700 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		ip("netns", "exec", peerNamespace, "/usr/bin/python3", "-c",
			"import socket, sys; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.sendto(b'policy', ('192.0.2.1', int(sys.argv[1])))",
			strconv.Itoa(port))
		buffer := make([]byte, 12)
		n, _, err := receiver.ReadFromUDP(buffer)
		if allowed && (err != nil || string(buffer[:n]) != "policy") || !allowed && !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("outbound UDP port %d allowed=%t: %q, %v", port, allowed, buffer[:n], err)
		}
	}
	datagram(true)
	policy.Rules[2] = GuestRule{Direction: "out", Action: "drop", Protocol: "udp", Port: uint16(port)}
	if err := applyGuestPolicy(ctx, id, tap, policy); err != nil {
		t.Fatal(err)
	}
	datagram(false)
	if err := applyGuestPolicy(ctx, id, tap, GuestPolicy{}); err != nil {
		t.Fatal(err)
	}
	datagram(true)
	probe(false, "192.0.2.2", "192.0.2.10", true)
	probe(true, "192.0.2.11", "192.0.2.1", true)
	t.Log("verified allowed and blocked IPv4/IPv6 sources, inbound rule order and policy removal over Open vSwitch")
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := RemoveFirewall(cleanup); err != nil {
			t.Error(err)
		}
	})
	deny := GuestRule{Direction: "out", Action: "drop", Protocol: "udp", Port: uint16(port)}
	allow := deny
	allow.Action = "allow"
	f := Firewall{Version: 1, Ports: []FirewallPort{{Kind: "vm", Device: tap, Rules: GuestRules{deny}}}}
	apply := func() {
		t.Helper()
		if err := f.Apply(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := f.Apply(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	datagram(false)
	f.Host = GuestRules{allow}
	apply()
	datagram(true)
	f.Cluster = GuestRules{deny}
	apply()
	datagram(false)
	bad := f
	bad.Cluster = GuestRules{}
	bad.Ports = append(bad.Ports, FirewallPort{Kind: "container", Device: "vethNotPresent"})
	if err := bad.Apply(ctx, true); err == nil {
		t.Fatal("missing port passed preflight")
	}
	if err := bad.Apply(ctx, false); err == nil {
		t.Fatal("missing port accepted")
	}
	datagram(false)
	// Force a kernel rejection after the destroy command in the same batch.
	if err := firewallTransaction(ctx, "destroy table netdev bbh_scoped\ndelete table netdev bbh_nonexistent_test\n", false); err == nil {
		t.Fatal("invalid transaction accepted")
	}
	datagram(false)
	if err := RemoveFirewall(ctx); err != nil {
		t.Fatal(err)
	}
	datagram(true)
}
