package compute

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"
)

var activeGuestAgentProbes sync.Map

func ReadGuestAgent(ctx context.Context, vm Definition) (GuestAgentReport, error) {
	return readGuestAgent(ctx, vm, SocketPath(vm.ID), true)
}

func readGuestAgent(ctx context.Context, vm Definition, monitor string, readAddresses bool) (GuestAgentReport, error) {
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
	if _, busy := activeGuestAgentProbes.LoadOrStore(socket, struct{}{}); busy {
		return GuestAgentReport{}, errors.New("the guest agent already has an active observation")
	}
	defer activeGuestAgentProbes.Delete(socket)
	err = withGuestAgent(probe, socket, func(client *guestAgent) error {
		if err := client.call("guest-ping", nil, nil); err != nil {
			return err
		}
		report.State = GuestAgentResponsive
		if !readAddresses {
			return nil
		}
		var interfaces []struct {
			Addresses []struct {
				IP     string `json:"ip-address"`
				Prefix int    `json:"prefix"`
			} `json:"ip-addresses"`
		}
		if err := client.call("guest-network-get-interfaces", nil, &interfaces); err != nil {
			return err
		}
		report.AddressesKnown = true
		seen := make(map[netip.Prefix]bool)
		for _, device := range interfaces {
			for _, item := range device.Addresses {
				address, err := netip.ParseAddr(item.IP)
				prefix := netip.PrefixFrom(address, item.Prefix)
				if err != nil || !guestAddressUsable(address) || !prefix.IsValid() || seen[prefix] {
					continue
				}
				if len(report.Addresses) == guestAgentAddressLimit {
					report.AddressesKnown, report.Addresses = false, nil
					return nil
				}
				seen[prefix] = true
				report.Addresses = append(report.Addresses, prefix.String())
			}
		}
		return nil
	})
	if err != nil && ctx.Err() != nil {
		return GuestAgentReport{}, ctx.Err()
	}
	return report, nil
}
