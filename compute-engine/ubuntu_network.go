package compute

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"virtualization-platform/network-engine"
)

type UbuntuNetwork struct {
	Address string   `json:"address"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns"`
}

// Valid checks the IPv4 profile against the guest provisioning rules.
func (n *UbuntuNetwork) Valid() bool { return n.valid() }

func (n *UbuntuNetwork) valid() bool {
	if n == nil {
		return true
	}
	prefix, err := netip.ParsePrefix(n.Address)
	validIP := func(a netip.Addr) bool { return a.Is4() && a.IsGlobalUnicast() && a.As4()[0] != 0 && a.As4()[0] < 224 }
	if err != nil || !validIP(prefix.Addr()) || prefix.Bits() < 1 || prefix.Bits() > 32 || len(n.DNS) < 1 || len(n.DNS) > 3 {
		return false
	}
	usable := func(a netip.Addr) bool {
		return validIP(a) && prefix.Contains(a) && (prefix.Bits() >= 31 || (a != prefix.Masked().Addr() && prefix.Contains(a.Next())))
	}
	if !usable(prefix.Addr()) {
		return false
	}
	if n.Gateway != "" {
		g, err := netip.ParseAddr(n.Gateway)
		if err != nil || g == prefix.Addr() || !usable(g) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, dns := range n.DNS {
		ip, err := netip.ParseAddr(dns)
		if err != nil || !validIP(ip) || seen[dns] {
			return false
		}
		seen[dns] = true
	}
	return true
}

func (n *UbuntuNetwork) config(d Definition) (map[string]any, string, error) {
	if !n.valid() || d.NetworkVLAN == 0 || !ValidID(d.ID) {
		return nil, "", errors.New("static Ubuntu networking requires a valid profile and a primary network")
	}
	mac := network.MAC(d.ID)
	nic := map[string]any{"match": map[string]string{"macaddress": mac}, "dhcp4": false, "addresses": []string{n.Address}, "nameservers": map[string]any{"addresses": n.DNS}}
	if n.Gateway != "" {
		nic["routes"] = []map[string]string{{"to": "default", "via": n.Gateway}}
	}
	check := fmt.Sprintf(`
iface=
for dev in /sys/class/net/*; do
 if [ "$(cat "$dev/address")" = '%s' ]; then iface=${dev##*/}; break; fi
done
test -n "$iface" || failed "network adapter missing"
ip -4 -o addr show dev "$iface" | awk '{print $4}' | grep -Fxq '%s' || failed "static IPv4 mismatch"
`, mac, n.Address)
	if n.Gateway != "" {
		check += fmt.Sprintf(`ip -4 route show default dev "$iface" | awk '$2=="via"{print $3}' | grep -Fxq '%s' || failed "default route mismatch"
`, n.Gateway)
	}
	for _, dns := range n.DNS {
		check += fmt.Sprintf(`resolvectl dns "$iface" | tr ' ' '\n' | grep -Fxq '%s' || failed "DNS mismatch"
`, dns)
	}
	return map[string]any{"version": 2, "ethernets": map[string]any{"primary": nic}}, check, nil
}

func ubuntuSSHCheck(p UbuntuProfile) string {
	if len(p.SSHKeys) == 0 {
		return ""
	}
	var check strings.Builder
	check.WriteString("home=$(getent passwd '" + p.Username + "' | cut -d: -f6)\ntest -n \"$home\" || failed 'missing home'\n")
	for _, key := range p.SSHKeys {
		fmt.Fprintf(&check, `awk '{print $1" "$2}' "$home/.ssh/authorized_keys" | grep -Fxq '%s' || failed "SSH key mismatch"
`, key)
	}
	return check.String()
}

func (n *UbuntuNetwork) equal(other *UbuntuNetwork) bool {
	if n == nil || other == nil {
		return n == other
	}
	return n.Address == other.Address && n.Gateway == other.Gateway && slices.Equal(n.DNS, other.DNS)
}
