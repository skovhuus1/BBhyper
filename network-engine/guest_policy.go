package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
)

const (
	MaxGuestAddresses = 16
	MaxGuestRules     = 12
)

var ErrGuestPolicyUnavailable = errors.New("the host could not enforce the VM guest network policy")

// Fixed arrays keep VM definitions comparable for revision and job replay.
type GuestAddresses [MaxGuestAddresses]netip.Addr
type GuestRules [MaxGuestRules]GuestRule

type GuestPolicy struct {
	Addresses GuestAddresses `json:"allowedIPs"`
	Rules     GuestRules     `json:"rules"`
	Priority  string         `json:"priority,omitempty"`
}

type GuestRule struct {
	Direction string       `json:"direction"`
	Action    string       `json:"action"`
	Protocol  string       `json:"protocol"`
	Peer      netip.Prefix `json:"peer,omitzero"`
	Port      uint16       `json:"port,omitempty"`
}

func (r GuestRule) valid() bool {
	if (r.Direction != "in" && r.Direction != "out") || (r.Action != "allow" && r.Action != "drop") ||
		(r.Peer.IsValid() && (r.Peer != r.Peer.Masked() || r.Peer.Addr().Is4In6() || r.Peer.Addr().Zone() != "")) {
		return false
	}
	switch r.Protocol {
	case "any":
		return r.Port == 0
	case "tcp", "udp":
		return true
	default:
		return false
	}
}

func (p GuestPolicy) Valid() bool {
	switch p.Priority {
	case "", "high", "low":
	default:
		return false
	}
	addresses := p.Addresses.values()
	rules := p.Rules.values()
	for i, ip := range addresses {
		if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLoopback() || ip.Is4In6() ||
			ip.Zone() != "" || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || slices.Contains(addresses[:i], ip) {
			return false
		}
	}
	for _, rule := range rules {
		if !rule.valid() {
			return false
		}
	}
	return true
}

func (addresses GuestAddresses) values() []netip.Addr {
	length := len(addresses)
	for length > 0 && !addresses[length-1].IsValid() {
		length--
	}
	return addresses[:length]
}

func (rules GuestRules) values() []GuestRule {
	length := len(rules)
	for length > 0 && rules[length-1] == (GuestRule{}) {
		length--
	}
	return rules[:length]
}

func (addresses GuestAddresses) MarshalJSON() ([]byte, error) {
	return json.Marshal(addresses.values())
}

func (addresses *GuestAddresses) UnmarshalJSON(value []byte) error {
	var entries []netip.Addr
	if err := json.Unmarshal(value, &entries); err != nil {
		return err
	}
	if len(entries) > len(addresses) || slices.Contains(entries, netip.Addr{}) {
		return errors.New("invalid VM allowed IP list")
	}
	*addresses = GuestAddresses{}
	copy(addresses[:], entries)
	return nil
}

func (rules GuestRules) MarshalJSON() ([]byte, error) {
	return json.Marshal(rules.values())
}

func (rules *GuestRules) UnmarshalJSON(value []byte) error {
	var entries []GuestRule
	parser := json.NewDecoder(bytes.NewReader(value))
	parser.DisallowUnknownFields()
	if err := parser.Decode(&entries); err != nil {
		return err
	}
	if len(entries) > len(rules) || slices.Contains(entries, GuestRule{}) {
		return errors.New("invalid VM traffic rule list")
	}
	*rules = GuestRules{}
	copy(rules[:], entries)
	return nil
}
