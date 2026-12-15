package network

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const nftCommand = "/usr/sbin/nft"

func GuestPolicyAvailable(ctx context.Context) bool {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, err := run(probe, nftCommand, "list", "tables", "netdev")
	return err == nil
}

func guestPolicyTable(id string) string {
	return "bbh_vif_" + strings.ReplaceAll(id, "-", "")
}

func policyFingerprint(policy GuestPolicy) string {
	encoded, _ := json.Marshal(policy)
	return fmt.Sprintf("bbhyper:%x", sha256.Sum256(encoded))
}

func guestPolicyScript(id, tap string, policy GuestPolicy) string {
	var script strings.Builder
	table := guestPolicyTable(id)
	fmt.Fprintf(&script, "destroy table netdev %s\n", table)
	if policy == (GuestPolicy{}) {
		return script.String()
	}
	fmt.Fprintf(&script, "table netdev %s {\ncomment %s\n", table, strconv.Quote(policyFingerprint(policy)))
	for _, direction := range []string{"out", "in"} {
		hook := "egress"
		if direction == "out" {
			hook = "ingress"
		}
		fmt.Fprintf(&script, "chain guest_%s {\ntype filter hook %s device %s priority 0; policy accept;\n", direction, hook, strconv.Quote(tap))
		if direction == "out" {
			// Classify before the first matching rule can accept traffic.
			// Linux PRIO maps 6 to the interactive band and 2 to bulk.
			switch policy.Priority {
			case "high":
				script.WriteString("meta priority set 0:6 counter\n")
			case "low":
				script.WriteString("meta priority set 0:2 counter\n")
			}
		}
		if direction == "out" && policy.Addresses != (GuestAddresses{}) {
			writeGuestAddressRules(&script, MAC(id), policy.Addresses)
		}
		for _, rule := range policy.Rules.values() {
			if rule.Direction == direction {
				writeGuestRule(&script, rule)
			}
		}
		script.WriteString("}\n")
	}
	script.WriteString("}\n")
	return script.String()
}

func writeGuestAddressRules(script *strings.Builder, mac string, addresses GuestAddresses) {
	var v4, v6, targets []string
	for _, ip := range addresses.values() {
		if ip.Is4() {
			v4 = append(v4, ip.String())
		} else {
			v6 = append(v6, ip.String())
			targets = append(targets, fmt.Sprintf("0x%x", ip.As16()))
		}
	}
	fmt.Fprintf(script, "ether saddr != %s counter drop\n", mac)
	if len(v4) != 0 {
		ips := strings.Join(v4, ", ")
		fmt.Fprintf(script, "arp saddr ether %s arp saddr ip { %s } accept\n", mac, ips)
		fmt.Fprintf(script, "arp operation request arp saddr ether %s arp saddr ip 0.0.0.0 arp daddr ip { %s } accept\n", mac, ips)
		script.WriteString("ip saddr 0.0.0.0 ip daddr 255.255.255.255 udp sport 68 udp dport 67 accept\n")
		fmt.Fprintf(script, "ip saddr != { %s } counter drop\n", ips)
	} else {
		script.WriteString("ether type ip counter drop\n")
	}
	if len(v6) != 0 {
		ips := strings.Join(v6, ", ")
		nd := strings.Join(targets, ", ")
		macBytes := strings.ReplaceAll(mac, ":", "")
		// DAD and advertisements are admitted only for the addresses owned by this VM.
		fmt.Fprintf(script, "ip6 saddr :: ip6 daddr ff02::1:ff00:0/104 ip6 nexthdr ipv6-icmp ip6 hoplimit 255 icmpv6 type nd-neighbor-solicit ip6 length 24 @th,64,128 { %s } accept\n", nd)
		fmt.Fprintf(script, "ip6 saddr { %s } ip6 nexthdr ipv6-icmp ip6 hoplimit 255 icmpv6 type nd-neighbor-advert @th,64,128 { %s } ip6 length 32 @th,192,64 0x0201%s accept\n", ips, nd, macBytes)
		script.WriteString("icmpv6 type { nd-router-advert, nd-redirect, nd-neighbor-advert } counter drop\n")
		fmt.Fprintf(script, "ip6 saddr != { %s } counter drop\n", ips)
	} else {
		script.WriteString("ether type ip6 counter drop\n")
	}
	script.WriteString("ether type != { ip, ip6 } counter drop\n")
}

func writeGuestRule(script *strings.Builder, rule GuestRule) {
	if rule.Peer.IsValid() {
		family := "ip6"
		if rule.Peer.Addr().Is4() {
			family = "ip"
		}
		address := "daddr"
		if rule.Direction == "in" {
			address = "saddr"
		}
		fmt.Fprintf(script, "%s %s %s ", family, address, rule.Peer)
	} else {
		script.WriteString("ether type { ip, ip6 } ")
	}
	if rule.Protocol != "any" {
		fmt.Fprintf(script, "meta l4proto %s ", rule.Protocol)
		if rule.Port != 0 {
			fmt.Fprintf(script, "%s dport %d ", rule.Protocol, rule.Port)
		}
	}
	verdict := "drop"
	if rule.Action == "allow" {
		verdict = "accept"
	}
	fmt.Fprintf(script, "counter %s\n", verdict)
}

func applyGuestPolicy(ctx context.Context, id, tap string, policy GuestPolicy) error {
	if !vmID.MatchString(id) || tap != TapName(id) || !policy.Valid() {
		return ErrGuestPolicyUnavailable
	}
	if _, err := os.Stat(nftCommand); err != nil && errors.Is(err, os.ErrNotExist) && policy == (GuestPolicy{}) {
		return nil
	}
	capped, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(capped, nftCommand, "-f", "-")
	command.Stdin = strings.NewReader(guestPolicyScript(id, tap, policy))
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrGuestPolicyUnavailable, strings.TrimSpace(string(output)), err)
	}
	if policy != (GuestPolicy{}) {
		if err := verifyGuestPolicy(capped, id, policy); err != nil {
			return fmt.Errorf("%w: %w", ErrGuestPolicyUnavailable, err)
		}
	}
	return nil
}

func GuestPolicyObserved(ctx context.Context, id string, policy GuestPolicy) bool {
	if !vmID.MatchString(id) || policy == (GuestPolicy{}) {
		return false
	}
	return verifyGuestPolicy(ctx, id, policy) == nil
}

func verifyGuestPolicy(ctx context.Context, id string, policy GuestPolicy) error {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	expected := guestPolicyTable(id)
	result, err := run(probe, nftCommand, "-j", "list", "table", "netdev", expected)
	if err != nil {
		return err
	}
	var response struct {
		Objects []struct {
			Table *struct {
				Family  string `json:"family"`
				Name    string `json:"name"`
				Comment string `json:"comment"`
			} `json:"table"`
			Chain *struct {
				Name   string `json:"name"`
				Hook   string `json:"hook"`
				Device string `json:"dev"`
			} `json:"chain"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(result), &response); err != nil {
		return err
	}
	var present, outbound, inbound bool
	var observedHooks []string
	for _, object := range response.Objects {
		if table := object.Table; table != nil {
			present = table.Family == "netdev" && table.Name == expected && table.Comment == policyFingerprint(policy)
		}
		if chain := object.Chain; chain != nil {
			observedHooks = append(observedHooks, chain.Name+"/"+chain.Hook+"/"+chain.Device)
			wanted := TapName(id)
			switch {
			case chain.Name == "guest_out" && chain.Hook == "ingress":
				outbound = chain.Device == wanted || chain.Device == "" &&
					verifyNetdevChainDevice(probe, expected, chain.Name, wanted, unix.NF_NETDEV_INGRESS) == nil
			case chain.Name == "guest_in" && chain.Hook == "egress":
				inbound = chain.Device == wanted || chain.Device == "" &&
					verifyNetdevChainDevice(probe, expected, chain.Name, wanted, unix.NF_NETDEV_EGRESS) == nil
			}
		}
	}
	if !present || !outbound || !inbound {
		return fmt.Errorf("policy table verified=%t, inbound verified=%t, outbound verified=%t, hooks=%s",
			present, inbound, outbound, strings.Join(observedHooks, ","))
	}
	return nil
}
