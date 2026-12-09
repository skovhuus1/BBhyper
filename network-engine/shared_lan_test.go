package network

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestSharedLANProfileMatchesLiveManagement(t *testing.T) {
	plan := SharedLANPlan{
		Addresses: []netip.Prefix{netip.MustParsePrefix("192.0.2.9/24")},
		Gateway:   netip.MustParseAddr("192.0.2.2"),
	}
	for _, entry := range []struct {
		name    string
		profile sharedLANProfile
		want    bool
	}{
		{"DHCP", sharedLANProfile{method: "dhcp"}, true},
		{"cidr", sharedLANProfile{method: "static", address: "192.0.2.9/24", gateway: "192.0.2.2"}, true},
		{"legacy mask", sharedLANProfile{method: "static", address: "192.0.2.9", mask: "255.255.255.0", gateway: "192.0.2.2"}, true},
		{"different address", sharedLANProfile{method: "static", address: "192.0.2.8/24", gateway: "192.0.2.2"}, false},
		{"different gateway", sharedLANProfile{method: "static", address: "192.0.2.9/24", gateway: "192.0.2.3"}, false},
		{"conflicting mask", sharedLANProfile{method: "static", address: "192.0.2.9/24", mask: "255.255.0.0", gateway: "192.0.2.2"}, false},
	} {
		t.Run(entry.name, func(t *testing.T) {
			if got := sharedLANProfileMatches(plan, entry.profile); got != entry.want {
				t.Fatalf("profile match = %v, want %v", got, entry.want)
			}
		})
	}
}

func TestSharedLANProfileMovesManagementOnly(t *testing.T) {
	const profile = "# management and storage\n" +
		"source /etc/network/interfaces.d/*\n" +
		"allow-hotplug enp0s8 enp0s9 # start storage here too\n" +
		"iface enp0s8 inet static # keep the management address\n" +
		"    address 192.0.2.9/24\n" +
		"    gateway 192.0.2.2\n" +
		"    dns-nameservers 192.0.2.2\n" +
		"iface enp0s8 inet6 auto\n" +
		"    privext 0\n" +
		"iface enp0s9 inet manual\n"
	const expected = "# management and storage\n" +
		"source /etc/network/interfaces.d/*\n" +
		"allow-hotplug enp0s9 # start storage here too\n" +
		"auto bbh-mgmt\n" +
		"iface bbh-mgmt inet static # keep the management address\n" +
		"    address 192.0.2.9/24\n" +
		"    gateway 192.0.2.2\n" +
		"    dns-nameservers 192.0.2.2\n" +
		"iface bbh-mgmt inet6 auto\n" +
		"    privext 0\n" +
		"iface enp0s9 inet manual\n"
	got, err := sharedLANProfileFor([]byte(profile), "enp0s8")
	if err != nil {
		t.Fatal(err)
	}
	if !got.changed || got.method != "static" || string(got.candidate) != expected {
		t.Fatalf("unexpected management profile: %s (%s, changed=%v)", got.candidate, got.method, got.changed)
	}
}

func TestSharedLANProfilePreservesDHCPClientConfiguration(t *testing.T) {
	profile := "auto enp0s8\r\niface enp0s8 inet dhcp\r\n    clientid example\r\n    metric 1024\r\n"
	expected := "auto bbh-mgmt\r\niface bbh-mgmt inet dhcp\r\n    clientid example\r\n    metric 1024\r\n"
	got, err := sharedLANProfileFor([]byte(profile), "enp0s8")
	if err != nil {
		t.Fatal(err)
	}
	if got.method != "dhcp" || string(got.candidate) != expected {
		t.Fatalf("unexpected DHCP profile: %q", got.candidate)
	}
}

func TestSharedLANProfileRejectsAmbiguousConfiguration(t *testing.T) {
	for _, entry := range []struct {
		name        string
		profile     string
		wantMessage string
	}{
		{"duplicate management", "iface enp0s8 inet dhcp\niface enp0s8 inet static\n", "one DHCP or static IPv4 declaration"},
		{"custom hook", "iface enp0s8 inet dhcp\n    post-up /usr/local/bin/network-ready\n", "unsupported management interface option: post-up"},
		{"internal name taken", "iface bbh-mgmt inet dhcp\niface enp0s8 inet dhcp\n", "already configured"},
		{"custom activation", "allow-storage enp0s8\niface enp0s8 inet dhcp\n", "custom management activation class"},
		{"mapping", "mapping enp0s*\niface enp0s8 inet dhcp\n", "interface mappings and renames"},
	} {
		t.Run(entry.name, func(t *testing.T) {
			_, err := sharedLANProfileFor([]byte(entry.profile), "enp0s8")
			if !errors.Is(err, ErrSharedLANConfiguration) || !strings.Contains(err.Error(), entry.wantMessage) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
