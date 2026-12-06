package compute

import (
	"context"
	"fmt"

	"virtualization-platform/network-engine"
)

func checkLiveMigrationGuestNetwork(ctx context.Context, vm Definition, required uint16) (uint16, error) {
	if err := vm.CheckNetworkGroups(network.GroupsDir); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrFailoverNetwork, err)
	}
	return checkVMGuestUplinks(ctx, vm, required)
}

func checkVMGuestUplinks(ctx context.Context, vm Definition, required uint16) (uint16, error) {
	var ports []network.VMPort
	for _, adapter := range vm.NetworkAdapters() {
		if !adapter.Connected() {
			continue
		}
		if adapter.VLAN > 1 && adapter.Generation == "" {
			group, err := network.Group(network.GroupsDir, adapter.VLAN)
			if err != nil {
				return 0, fmt.Errorf("%w: %w", ErrFailoverNetwork, err)
			}
			adapter.Generation = group.Generation
		}
		ports = append(ports, adapter.VMPort)
	}
	observed, err := network.CheckVMGuestUplinks(ctx, ports)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", network.ErrGuestUplinkUnavailable, err)
	}
	if required&^observed != 0 {
		return 0, fmt.Errorf("%w: no matching uplink for VM adapter slots %#x", network.ErrGuestUplinkUnavailable, required&^observed)
	}
	return observed, nil
}
