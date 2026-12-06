package compute

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"virtualization-platform/network-engine"
)

var (
	ErrNetworkHotplugUnsupported = errors.New("the running VM has no compatible PCIe network slot")
	ErrNetworkHotplugConflict    = errors.New("the running VM network slot is already occupied")
	ErrNetworkHotplugInactive    = errors.New("the VM is not running")
	ErrNetworkHotplugPending     = errors.New("the running VM has not confirmed the saved network adapter")
)

type qmpNetworkPCIDevice struct {
	ID       string `json:"qdev_id"`
	Slot     int    `json:"slot"`
	Function int    `json:"function"`
	Bridge   *struct {
		Devices []qmpNetworkPCIDevice `json:"devices"`
	} `json:"pci_bridge"`
}

func CheckLiveNetworkAdapter(ctx context.Context, vm Definition, port network.VMPort) (bool, error) {
	if !vm.NetworkHotplug || !ValidID(vm.ID) || !port.Valid() || port.Slot > network.MaxAdditionalNetworkAdapterSlot {
		return false, ErrNetworkHotplugUnsupported
	}
	var attached bool
	err := withMonitor(ctx, SocketPath(vm.ID), func(monitor *qmp) error {
		var err error
		attached, err = monitor.observeHotplugNIC(vm.ID, port.Slot)
		return err
	})
	return attached, err
}

// ApplyLiveNetworkAdapter confirms the final QEMU device and Open vSwitch
// connection for a saved definition. The caller holds the network group and
// VM definition locks in that order.
func ApplyLiveNetworkAdapter(ctx context.Context, vm Definition, port network.VMPort) error {
	attached, err := CheckLiveNetworkAdapter(ctx, vm, port)
	if err != nil {
		return err
	}
	if err := network.EnsureLiveVMPortLocked(ctx, vm.ID, port, !attached); err != nil {
		return fmt.Errorf("%w: %v", ErrNetworkHotplugPending, err)
	}
	if attached {
		return nil
	}
	return withMonitor(ctx, SocketPath(vm.ID), func(monitor *qmp) error {
		attached, err := monitor.observeHotplugNIC(vm.ID, port.Slot)
		if err != nil || attached {
			return err
		}
		return monitor.attachLiveNetworkNIC(vm, port)
	})
}

func (m *qmp) observeHotplugNIC(vmID string, slot uint8) (bool, error) {
	var state Status
	if err := m.call("query-status", &state); err != nil {
		return false, err
	}
	if !state.Running || state.State != "running" {
		return false, ErrNetworkHotplugInactive
	}
	var buses []struct {
		Devices []qmpNetworkPCIDevice `json:"devices"`
	}
	if err := m.call("query-pci", &buses); err != nil {
		return false, err
	}
	rootID := qemuNetworkRootPort(slot)
	for _, bus := range buses {
		for _, device := range bus.Devices {
			if device.ID == rootID {
				return m.observeNetworkRootPort(vmID, slot, device)
			}
		}
	}
	return false, ErrNetworkHotplugUnsupported
}

func (m *qmp) observeNetworkRootPort(vmID string, slot uint8, root qmpNetworkPCIDevice) (bool, error) {
	if root.Bridge == nil || root.Slot != 0x1a+int(slot)/8 || root.Function != int(slot)%8 {
		return false, ErrNetworkHotplugUnsupported
	}
	children := root.Bridge.Devices
	if len(children) == 0 {
		return false, nil
	}
	id := qemuHotplugNIC(slot)
	if len(children) != 1 || children[0].ID != id || children[0].Slot != 0 || children[0].Function != 0 {
		return false, ErrNetworkHotplugConflict
	}
	properties := []struct{ name, want string }{
		{"mac", network.MAC(network.VMPortID(vmID, slot))},
		{"netdev", qemuAdapterNetdev(slot)},
	}
	for _, property := range properties {
		var actual string
		if err := m.callWith("qom-get", map[string]string{
			"path": "/machine/peripheral/" + id, "property": property.name,
		}, &actual); err != nil {
			return false, err
		}
		if actual != property.want {
			return false, ErrNetworkHotplugConflict
		}
	}
	return true, nil
}

func (m *qmp) attachLiveNetworkNIC(vm Definition, port network.VMPort) error {
	id := qemuAdapterNetdev(port.Slot)
	// No device owns this reserved slot. Remove a backend left by an interrupted
	// request before opening the same managed TAP on a new QMP backend.
	err := m.callWith("netdev_del", map[string]string{"id": id}, nil)
	var rejection qmpRejection
	if err != nil && (!errors.As(err, &rejection) || rejection.class != "DeviceNotFound") {
		return err
	}
	err = m.callWith("netdev_add", map[string]any{
		"type": "tap", "id": id, "ifname": network.TapName(network.VMPortID(vm.ID, port.Slot)),
		"script": "no", "downscript": "no",
	}, nil)
	if err != nil {
		return err
	}
	device := map[string]any{
		"driver": string(NICVirtIO), "id": qemuHotplugNIC(port.Slot), "netdev": id,
		"mac": network.MAC(network.VMPortID(vm.ID, port.Slot)), "bus": qemuNetworkRootPort(port.Slot), "addr": "0x0",
	}
	if index := hotplugNetworkBootIndex(vm, port.Slot); index > 0 {
		device["bootindex"] = index
	}
	if err := m.callWith("device_add", device, nil); err != nil {
		return err
	}
	attached, err := m.observeHotplugNIC(vm.ID, port.Slot)
	if err != nil {
		return err
	}
	if !attached {
		return ErrNetworkHotplugPending
	}
	return nil
}

func hotplugNetworkBootIndex(vm Definition, slot uint8) int {
	if vm.BootOrder == "" || vm.UbuntuAutoinstall && vm.FinishedInstallation == (ISOAttachment{}) {
		return 0
	}
	for _, adapter := range vm.NetworkAdapters() {
		if adapter.Connected() {
			if adapter.Slot == slot {
				index, _ := strconv.Atoi(vm.BootOrder.indexes(vm.AttachedISO().Valid(), true)[BootPXE])
				return index
			}
			break
		}
	}
	return 0
}
