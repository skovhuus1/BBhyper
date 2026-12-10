package network

import (
	"net/netip"
	"slices"
)

const maxObservedGuestIPs = 16

func usableGuestIP(address netip.Addr) bool {
	return address.IsValid() && address == address.Unmap() && address.Zone() == "" &&
		(address.IsGlobalUnicast() || address.IsLinkLocalUnicast())
}

func ValidObservedGuestIPs(values []string) bool {
	if len(values) > maxObservedGuestIPs {
		return false
	}
	var previous netip.Addr
	for _, value := range values {
		address, err := netip.ParseAddr(value)
		if err != nil || !usableGuestIP(address) || address.String() != value || address.Compare(previous) <= 0 {
			return false
		}
		previous = address
	}
	return true
}

func observedGuestIPs(values []netip.Addr) []string {
	slices.SortFunc(values, netip.Addr.Compare)
	values = slices.Compact(values)
	var result []string
	for _, value := range values[:min(len(values), maxObservedGuestIPs)] {
		result = append(result, value.String())
	}
	return result
}
