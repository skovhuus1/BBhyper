package compute

import (
	"net/netip"
	"path/filepath"
)

const (
	GuestAgentDisabled     = "disabled"
	GuestAgentInactive     = "inactive"
	GuestAgentUnresponsive = "unresponsive"
	GuestAgentResponsive   = "responsive"
	guestAgentAddressLimit = 128
)

type GuestAgentReport struct {
	VMID           string   `json:"vmId"`
	State          string   `json:"state"`
	AddressesKnown bool     `json:"addressesKnown"`
	Addresses      []string `json:"addresses,omitempty"`
}

func (report GuestAgentReport) Valid(vm string) bool {
	if !ValidID(vm) || report.VMID != vm || len(report.Addresses) > guestAgentAddressLimit {
		return false
	}
	switch report.State {
	case GuestAgentResponsive:
		if !report.AddressesKnown && len(report.Addresses) != 0 {
			return false
		}
	case GuestAgentDisabled, GuestAgentInactive, GuestAgentUnresponsive:
		return !report.AddressesKnown && len(report.Addresses) == 0
	default:
		return false
	}
	seen := make(map[netip.Prefix]bool, len(report.Addresses))
	for _, value := range report.Addresses {
		address, err := netip.ParsePrefix(value)
		if err != nil || !guestAddressUsable(address.Addr()) || seen[address] {
			return false
		}
		seen[address] = true
	}
	return true
}

func guestAddressUsable(address netip.Addr) bool {
	return address.IsValid() && !address.IsUnspecified() && !address.IsLoopback() && !address.IsMulticast()
}

func guestAgentSocket(monitor string) string {
	return filepath.Join(filepath.Dir(monitor), "guest-agent.sock")
}
