package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A document is the complete policy of one node. Cluster rules are shared by
// the participating hosts. Never flush guest anti-spoof rules or user tables.
type Firewall struct {
	Version int            `json:"version"`
	Cluster GuestRules     `json:"cluster"`
	Host    GuestRules     `json:"host"`
	Ports   []FirewallPort `json:"ports"`
}
type FirewallPort struct {
	Kind   string     `json:"kind"`
	Device string     `json:"device"`
	Rules  GuestRules `json:"rules"`
}

// Each member receives the same document. Validate all members before
// selecting the local rules so a malformed peer cannot be silently ignored.
type ClusterFirewall struct {
	Version int              `json:"version"`
	Cluster GuestRules       `json:"cluster"`
	Nodes   []FirewallMember `json:"nodes"`
}

type FirewallMember struct {
	Name  string         `json:"name"`
	Host  GuestRules     `json:"host"`
	Ports []FirewallPort `json:"ports"`
}

var firewallMemberName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$")

func (c ClusterFirewall) ForNode(name string) (Firewall, error) {
	var selected Firewall
	if len(c.Nodes) == 0 || len(c.Nodes) > 256 {
		return Firewall{}, errors.New("expected 1 to 256 firewall members")
	}
	seen := make(map[string]bool)
	for _, member := range c.Nodes {
		if !firewallMemberName.MatchString(member.Name) || seen[member.Name] {
			return Firewall{}, errors.New("invalid or duplicate firewall member")
		}
		seen[member.Name] = true
		local := Firewall{Version: c.Version, Cluster: c.Cluster, Host: member.Host, Ports: member.Ports}
		if _, err := local.Script(); err != nil {
			return Firewall{}, fmt.Errorf("member %s: %w", member.Name, err)
		}
		if member.Name == name {
			selected = local
		}
	}
	if !seen[name] {
		return Firewall{}, errors.New("member missing from cluster firewall")
	}
	return selected, nil
}

var firewallDevice = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$")
var firewallTap = regexp.MustCompile("^bbv[0-9a-f]{12}$")

func (f Firewall) Script() (string, error) {
	invalid := errors.New("invalid firewall document, port or rule")
	if f.Version != 1 || len(f.Ports) == 0 || len(f.Ports) > 256 || !(GuestPolicy{Rules: f.Cluster}).Valid() || !(GuestPolicy{Rules: f.Host}).Valid() {
		return "", invalid
	}
	var s strings.Builder
	s.WriteString("destroy table netdev bbh_scoped\ntable netdev bbh_scoped {\n")
	seen := map[string]bool{}
	for index, port := range f.Ports {
		if !firewallDevice.MatchString(port.Device) || port.Device == "lo" || seen[port.Device] || !(GuestPolicy{Rules: port.Rules}).Valid() {
			return "", invalid
		}
		seen[port.Device] = true
		switch port.Kind {
		case "vm":
			if !firewallTap.MatchString(port.Device) {
				return "", invalid
			}
		case "container":
			if !strings.HasPrefix(port.Device, "veth") {
				return "", invalid
			}
		case "host":
			if firewallTap.MatchString(port.Device) || strings.HasPrefix(port.Device, "veth") {
				return "", invalid
			}
		default:
			return "", invalid
		}
		for _, direction := range []string{"in", "out"} {
			hook := "ingress"
			// On the host end of a guest link, guest egress is host ingress.
			if (direction == "in") != (port.Kind == "host") {
				hook = "egress"
			}
			fmt.Fprintf(&s, "chain %s_%d_%s {\ntype filter hook %s device %s priority -10; policy accept;\n", port.Kind, index, direction, hook, strconv.Quote(port.Device))
			// One chain per port and direction gives deterministic first-match behavior.
			for _, rules := range []GuestRules{f.Cluster, f.Host, port.Rules} {
				for _, rule := range rules.values() {
					if rule.Direction == direction {
						writeGuestRule(&s, rule)
					}
				}
			}
			s.WriteString("}\n")
		}
	}
	s.WriteString("}\n")
	return s.String(), nil
}

// nft applies the entire transaction or retains the previous table. Do not
// fall back to per-rule application when a device is absent or unsupported.
func (f Firewall) Apply(ctx context.Context, check bool) error {
	script, err := f.Script()
	if err != nil {
		return err
	}
	// Some kernels accept a hook for an absent device. Never replace a
	// working ruleset while a requested link is missing.
	for _, port := range f.Ports {
		if _, err := net.InterfaceByName(port.Device); err != nil {
			return fmt.Errorf("firewall interface %q: %w", port.Device, err)
		}
	}
	return firewallTransaction(ctx, script, check)
}
func RemoveFirewall(ctx context.Context) error {
	return firewallTransaction(ctx, "destroy table netdev bbh_scoped\n", false)
}
func firewallTransaction(ctx context.Context, script string, check bool) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{"-f", "-"}
	if check {
		args = append([]string{"--check"}, args...)
	}
	cmd := exec.CommandContext(ctx, nftCommand, args...)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("firewall transaction: %w: %.512s", err, out)
	}
	return nil
}
