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
	VMID               string                     `json:"vmId"`
	State              string                     `json:"state"`
	AddressesKnown     bool                       `json:"addressesKnown"`
	Addresses          []string                   `json:"addresses,omitempty"`
	AdapterMAC         string                     `json:"adapterMac,omitempty"`
	AdapterAddresses   []string                   `json:"adapterAddresses,omitempty"`
	AdditionalAdapters []GuestAgentNetworkAdapter `json:"additionalAdapters,omitempty"`
	AgentVersion       string                     `json:"agentVersion,omitempty"`
	OSName             string                     `json:"osName,omitempty"`
	KernelRelease      string                     `json:"kernelRelease,omitempty"`
}

type GuestAgentNetworkAdapter struct {
	Slot      uint8    `json:"slot"`
	MAC       string   `json:"mac"`
	Addresses []string `json:"addresses,omitempty"`
}

func (report GuestAgentReport) Valid(vm string) bool {
	if !ValidID(vm) || report.VMID != vm || len(report.Addresses) > guestAgentAddressLimit || len(report.AdapterAddresses) > guestAgentAddressLimit ||
		(report.AdapterMAC != "" && (!report.AddressesKnown || report.AdapterMAC != network.MAC(vm))) ||
		(len(report.AdapterAddresses) != 0 && report.AdapterMAC == "") ||
		(len(report.AdditionalAdapters) != 0 && !report.AddressesKnown) ||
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
	if !validAdapterAddresses(report.AdapterAddresses, seen) {
		return false
	}
	var lastSlot uint8
	for _, adapter := range report.AdditionalAdapters {
		if adapter.Slot <= lastSlot || adapter.Slot > network.MaxAdditionalNetworkAdapterSlot ||
			adapter.MAC != network.MAC(network.VMPortID(vm, adapter.Slot)) || !validAdapterAddresses(adapter.Addresses, seen) {
			return false
		}
		lastSlot = adapter.Slot
	}
	return true
}

func validAdapterAddresses(addresses []string, known map[netip.Prefix]bool) bool {
	if len(addresses) > guestAgentAddressLimit {
		return false
	}
	seen := make(map[netip.Prefix]bool, len(addresses))
	for _, value := range addresses {
		address, err := netip.ParsePrefix(value)
		if err != nil || !known[address] || seen[address] {
			return false
		}
		seen[address] = true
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
