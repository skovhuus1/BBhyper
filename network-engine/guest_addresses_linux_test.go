package network

import (
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

func TestGuestAddressFilterAndObservation(t *testing.T) {
	mac := net.HardwareAddr{0x02, 0xab, 0xcd, 0xef, 0x01, 0x23}
	filter, err := bpf.NewVM(guestAddressFilter(mac))
	if err != nil {
		t.Fatal(err)
	}
	ethernet := func(kind uint16) []byte {
		frame := make([]byte, 80)
		copy(frame[6:12], mac)
		binary.BigEndian.PutUint16(frame[12:14], kind)
		return frame
	}
	assert := func(label string, frame []byte, want string) {
		t.Helper()
		length, err := filter.Run(frame)
		if err != nil {
			t.Fatal(err)
		}
		if address := guestFrameAddress(frame[:length]); address.IsValid() != (want != "") ||
			address.IsValid() && address.String() != want {
			t.Fatalf("%s: capture %d bytes, address %s, expected %q", label, length, address, want)
		}
	}
	arp := ethernet(unix.ETH_P_ARP)
	binary.BigEndian.PutUint16(arp[14:16], 1)
	binary.BigEndian.PutUint16(arp[16:18], unix.ETH_P_IP)
	arp[18], arp[19] = 6, 4
	copy(arp[22:28], mac)
	copy(arp[28:32], []byte{192, 0, 2, 15})
	assert("guest ARP", arp, "192.0.2.15")
	arp[27]++
	assert("ARP points to another MAC", arp, "")
	arp[27]--
	clear(arp[28:32])
	assert("ARP probe without an assigned address", arp, "")

	ipv4 := ethernet(unix.ETH_P_IP)
	ipv4[14], ipv4[23] = 0x46, unix.IPPROTO_TCP
	copy(ipv4[26:30], []byte{203, 0, 113, 9})
	ipv4[14+24+13] = 2
	assert("IPv4 TCP SYN with header options", ipv4, "203.0.113.9")
	ipv4[14+24+13] = 0x10
	assert("IPv4 TCP data", ipv4, "")
	ipv4[23] = unix.IPPROTO_ICMP
	assert("IPv4 ICMP", ipv4, "203.0.113.9")
	ipv4[6]++
	assert("other source MAC", ipv4, "")

	ipv6 := ethernet(unix.ETH_P_IPV6)
	ipv6[14], ipv6[20] = 0x60, unix.IPPROTO_ICMPV6
	address := netip.MustParseAddr("2001:db8::11").As16()
	copy(ipv6[22:38], address[:])
	assert("IPv6 ICMP", ipv6, "2001:db8::11")
	ipv6[20], ipv6[67] = unix.IPPROTO_TCP, 0x12
	assert("IPv6 TCP SYN-ACK", ipv6, "2001:db8::11")
	ipv6[67] = 0x10
	assert("IPv6 TCP data", ipv6, "")
}

func TestSharedLANObservationsUseResolvedNeighbors(t *testing.T) {
	input := `[
		{"dst":"10.0.2.107","lladdr":"02:F2:57:1A:23:00","state":["STALE"]},
		{"dst":"fe80::23","lladdr":"02:f2:57:1a:23:00","state":["REACHABLE"]},
		{"dst":"10.0.2.30","lladdr":"02:f2:57:1a:23:00","state":["FAILED"]},
		{"dst":"10.0.2.40","lladdr":"02:f2:57:1a:23:00","state":["PERMANENT"]}
	]`
	neighbors := observedGuestIPs(parseGuestNeighbors(input)["02:f2:57:1a:23:00"])
	if !ValidObservedGuestIPs(neighbors) || !slices.Equal(neighbors, []string{"10.0.2.107", "fe80::23"}) {
		t.Fatalf("unexpected observations: %v", neighbors)
	}
}
