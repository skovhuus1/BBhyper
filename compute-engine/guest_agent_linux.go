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
			report.readAddresses(client, mac, vm.AdditionalNetworkAdapters)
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

type guestAgentInterface struct {
	Name            string `json:"name"`
	HardwareAddress string `json:"hardware-address"`
	Addresses       []struct {
		IP     string `json:"ip-address"`
		Prefix int    `json:"prefix"`
	} `json:"ip-addresses"`
}

func (report *GuestAgentReport) readAddresses(client *guestAgent, adapterMAC string, additional VMAdditionalNetworkAdapters) {
	var interfaces []guestAgentInterface
	if client.call("guest-network-get-interfaces", nil, &interfaces) != nil {
		return
	}
	adapters := additional.Items()
	allowed := make(map[string]bool, len(adapters)+1)
	if adapterMAC != "" {
		allowed[adapterMAC] = true
	}
	for _, adapter := range adapters {
		allowed[network.MAC(network.VMPortID(report.VMID, adapter.Slot))] = true
	}
	var addresses []string
	seen := make(map[netip.Prefix]bool)
	interfaceAddresses := make(map[string][]string, len(allowed))
	interfaceSeen := make(map[string]map[netip.Prefix]bool, len(allowed))
	for _, device := range interfaces {
		mac, err := net.ParseMAC(device.HardwareAddress)
		knownMAC := ""
		if err == nil && allowed[mac.String()] {
			knownMAC = mac.String()
			if interfaceSeen[knownMAC] == nil {
				interfaceSeen[knownMAC] = make(map[netip.Prefix]bool)
			}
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
			if knownMAC != "" && !interfaceSeen[knownMAC][prefix] {
				interfaceSeen[knownMAC][prefix] = true
				interfaceAddresses[knownMAC] = append(interfaceAddresses[knownMAC], prefix.String())
			}
		}
	}
	report.AddressesKnown, report.Addresses = true, addresses
	if interfaceSeen[adapterMAC] != nil {
		report.AdapterMAC, report.AdapterAddresses = adapterMAC, interfaceAddresses[adapterMAC]
	}
	for _, adapter := range adapters {
		mac := network.MAC(network.VMPortID(report.VMID, adapter.Slot))
		if interfaceSeen[mac] != nil {
			report.AdditionalAdapters = append(report.AdditionalAdapters, GuestAgentNetworkAdapter{
				Slot: adapter.Slot, MAC: mac, Addresses: interfaceAddresses[mac],
			})
		}
	}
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
