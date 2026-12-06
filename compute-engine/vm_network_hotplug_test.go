package compute

import (
	"slices"
	"strings"
	"testing"

	"virtualization-platform/network-engine"
)

func TestQEMUNetworkHotplugTopology(t *testing.T) {
	vm := Definition{Version: Version, ID: NewID(), Name: "Network hotplug layout", VCPUs: 1,
		MemoryMiB: 384, DiskGiB: 1, BootOrder: "network,disk,cdrom"}
	arguments := func(vm Definition) []string {
		t.Helper()
		args, err := qemuArguments(vm, "disk.qcow2", "qmp.sock", "", "kvm")
		if err != nil {
			t.Fatal(err)
		}
		return args
	}
	legacy := arguments(vm)
	if slices.ContainsFunc(legacy, func(arg string) bool { return strings.HasPrefix(arg, "pcie-root-port,") }) ||
		!slices.ContainsFunc(legacy, func(arg string) bool { return strings.HasSuffix(arg, ",bootindex=1") }) {
		t.Fatal("a VM without configured network hotplug must keep its PCI and boot layout")
	}

	vm.NetworkHotplug = true
	empty := arguments(vm)
	rootPorts := func(args []string) []string {
		t.Helper()
		var result []string
		for _, arg := range args {
			if strings.HasPrefix(arg, "pcie-root-port,id=bbh-nic-port-") {
				result = append(result, arg)
			}
		}
		return result
	}
	ports := rootPorts(empty)
	if len(ports) != network.MaxAdditionalNetworkAdapterSlot+1 ||
		!strings.Contains(ports[0], "addr=0x1a.0,chassis=1,slot=1,multifunction=on") ||
		!strings.Contains(ports[len(ports)-1], "addr=0x1b.7,chassis=16,slot=16") {
		t.Fatalf("unexpected PCIe root ports: %v", ports)
	}
	diskBoot := func(args []string) bool {
		return slices.ContainsFunc(args, func(arg string) bool {
			return strings.HasPrefix(arg, "virtio-blk-pci,") && strings.HasSuffix(arg, ",bootindex=2")
		})
	}
	if !diskBoot(empty) {
		t.Fatal("the empty VM did not reserve the PXE boot position")
	}

	vm.NetworkVLAN = 204
	attached := arguments(vm)
	want := "virtio-net-pci,netdev=guestnet,mac=" + network.MAC(vm.ID) +
		",id=bbh-nic-0,bus=bbh-nic-port-0,addr=0x0,bootindex=1"
	if !slices.Equal(rootPorts(attached), ports) || !slices.Contains(attached, want) || !diskBoot(attached) {
		t.Fatalf("the attached VM changed the reserved hardware or boot layout: %v", attached)
	}

	vm.NICModel = NICE1000
	if !slices.Contains(arguments(vm), "e1000,netdev=guestnet,mac="+network.MAC(vm.ID)+",bootindex=1") {
		t.Fatal("the legacy NIC model moved off the original PCI bus")
	}

	vm.BootOrder = "disk,cdrom,network"
	vm.NICModel = NICVirtIO
	if !slices.Contains(arguments(vm), strings.TrimSuffix(want, "1")+"3") || hotplugNetworkBootIndex(vm, 0) != 3 {
		t.Fatal("cold and live attachment must reserve the same CD and PXE positions after ejection")
	}
}
