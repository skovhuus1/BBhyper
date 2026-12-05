package compute

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"virtualization-platform/network-engine"
)

func ReadGuestAgent(ctx context.Context, vm Definition) (GuestAgentReport, error) {
	return readGuestAgent(ctx, vm, SocketPath(vm.ID), true)
}

func readGuestAgent(ctx context.Context, vm Definition, monitor string, collectDetails bool) (GuestAgentReport, error) {
	report := GuestAgentReport{VMID: vm.ID, State: GuestAgentDisabled}
	if !vm.GuestAgentEnabled {
		return report, nil
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	state, err := State(probe, monitor)
	if err != nil {
		return GuestAgentReport{}, err
	}
	report.State = GuestAgentInactive
	if !state.Running || state.State != "running" {
		return report, nil
	}
	report.State = GuestAgentUnresponsive
	socket := guestAgentSocket(monitor)
	err = withManagedGuestAgent(probe, socket, func(client *guestAgent) error {
		if err := client.call("guest-ping", nil, nil); err != nil {
			return err
		}
		report.State = GuestAgentResponsive
		if collectDetails {
			var mac string
			if vm.NetworkVLAN != 0 {
				mac = network.MAC(vm.ID)
			}
			report.readAddresses(client, mac)
			report.readGuestSystem(client)
		}
		return nil
	})
	if errors.Is(err, errGuestAgentBusy) {
		return GuestAgentReport{}, err
	}
	if err != nil && ctx.Err() != nil {
		return GuestAgentReport{}, ctx.Err()
	}
	return report, nil
}

func (report *GuestAgentReport) readAddresses(client *guestAgent, adapterMAC string) {
	var interfaces []struct {
		HardwareAddress string `json:"hardware-address"`
		Addresses       []struct {
			IP     string `json:"ip-address"`
			Prefix int    `json:"prefix"`
		} `json:"ip-addresses"`
	}
	if client.call("guest-network-get-interfaces", nil, &interfaces) != nil {
		return
	}
	var addresses, adapterAddresses []string
	var observedMAC string
	seen := make(map[netip.Prefix]bool)
	adapterSeen := make(map[netip.Prefix]bool)
	for _, device := range interfaces {
		mac, err := net.ParseMAC(device.HardwareAddress)
		matchesAdapter := err == nil && mac.String() == adapterMAC
		if matchesAdapter {
			observedMAC = adapterMAC
		}
		for _, item := range device.Addresses {
			address, err := netip.ParseAddr(item.IP)
			prefix := netip.PrefixFrom(address, item.Prefix)
			if err != nil || !guestAddressUsable(address) || !prefix.IsValid() {
				continue
			}
			if !seen[prefix] {
				if len(addresses) == guestAgentAddressLimit {
					return
				}
				seen[prefix] = true
				addresses = append(addresses, prefix.String())
			}
			if matchesAdapter && !adapterSeen[prefix] {
				adapterSeen[prefix] = true
				adapterAddresses = append(adapterAddresses, prefix.String())
			}
		}
	}
	report.AddressesKnown, report.Addresses = true, addresses
	report.AdapterMAC, report.AdapterAddresses = observedMAC, adapterAddresses
}

func (report *GuestAgentReport) readGuestSystem(client *guestAgent) {
	var info struct {
		Version string `json:"version"`
	}
	if client.call("guest-info", nil, &info) == nil && validGuestInfo(info.Version) {
		report.AgentVersion = info.Version
	}
	var os struct {
		PrettyName    string `json:"pretty-name"`
		Name          string `json:"name"`
		KernelRelease string `json:"kernel-release"`
	}
	if client.call("guest-get-osinfo", nil, &os) != nil {
		return
	}
	if os.PrettyName != "" && validGuestInfo(os.PrettyName) {
		report.OSName = os.PrettyName
	} else if validGuestInfo(os.Name) {
		report.OSName = os.Name
	}
	if validGuestInfo(os.KernelRelease) {
		report.KernelRelease = os.KernelRelease
	}
}
