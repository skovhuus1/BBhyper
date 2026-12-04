package compute

import (
	"net/netip"
	"path/filepath"
	"strings"
	"unicode"

	"virtualization-platform/network-engine"
)

const (
	GuestAgentDisabled     = "disabled"
	GuestAgentInactive     = "inactive"
	GuestAgentUnresponsive = "unresponsive"
	GuestAgentResponsive   = "responsive"
	guestAgentAddressLimit = 128
)

type GuestAgentReport struct {
	VMID             string   `json:"vmId"`
	State            string   `json:"state"`
	AddressesKnown   bool     `json:"addressesKnown"`
	Addresses        []string `json:"addresses,omitempty"`
	AdapterMAC       string   `json:"adapterMac,omitempty"`
	AdapterAddresses []string `json:"adapterAddresses,omitempty"`
	AgentVersion     string   `json:"agentVersion,omitempty"`
	OSName           string   `json:"osName,omitempty"`
	KernelRelease    string   `json:"kernelRelease,omitempty"`
}

func (report GuestAgentReport) Valid(vm string) bool {
	if !ValidID(vm) || report.VMID != vm || len(report.Addresses) > guestAgentAddressLimit || len(report.AdapterAddresses) > guestAgentAddressLimit ||
		(report.AdapterMAC != "" && (!report.AddressesKnown || report.AdapterMAC != network.MAC(vm))) ||
		(len(report.AdapterAddresses) != 0 && report.AdapterMAC == "") ||
		!validGuestInfo(report.AgentVersion) || !validGuestInfo(report.OSName) || !validGuestInfo(report.KernelRelease) {
		return false
	}
	switch report.State {
	case GuestAgentResponsive:
		if !report.AddressesKnown && len(report.Addresses) != 0 {
			return false
		}
	case GuestAgentDisabled, GuestAgentInactive, GuestAgentUnresponsive:
		return !report.AddressesKnown && len(report.Addresses) == 0 && report.AgentVersion == "" && report.OSName == "" && report.KernelRelease == ""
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
	for _, value := range report.AdapterAddresses {
		address, err := netip.ParsePrefix(value)
		if err != nil || !seen[address] {
			return false
		}
		delete(seen, address)
	}
	return true
}

func validGuestInfo(value string) bool {
	return len(value) <= 256 && strings.IndexFunc(value, unicode.IsControl) == -1
}

func guestAddressUsable(address netip.Addr) bool {
	return address.IsValid() && !address.IsUnspecified() && !address.IsLoopback() && !address.IsMulticast()
}

func guestAgentSocket(monitor string) string {
	return filepath.Join(filepath.Dir(monitor), "guest-agent.sock")
}
