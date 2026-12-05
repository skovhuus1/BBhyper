package compute

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"virtualization-platform/network-engine"
)

func TestVMNetworkAdaptersKeepPrimaryIdentityAndBootOrder(t *testing.T) {
	vm := Definition{Version: Version, ID: NewID(), Name: "Network identity", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1,
		NetworkVLAN: 190, BootOrder: "network,disk,cdrom"}
	firstRevision := vm.Revision()
	oldJSON, err := json.Marshal(vm)
	if err != nil || strings.Contains(string(oldJSON), "additionalNetworkAdapters") {
		t.Fatalf("single adapter definition unexpectedly changed: %s (%v)", oldJSON, err)
	}
	extra, err := NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{
		{VMPort: network.VMPort{Slot: 2, VLAN: 191, Generation: strings.Repeat("a", 64)}, Model: NICE1000},
		{VMPort: network.VMPort{Slot: 1, VLAN: 192, Generation: strings.Repeat("b", 64)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	vm.SetAdditionalNetworkAdapters(extra)
	if err := vm.Validate(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir, vm.ID)
	if err != nil || loaded != vm || loaded.Version != MultipleNetworkAdaptersVersion {
		t.Fatalf("persisted VM is not identical: %+v (%v)", loaded, err)
	}
	args, err := qemuArguments(loaded, filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "qmp.sock"), "", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, "virtio-net-pci,netdev=guestnet,mac="+network.MAC(vm.ID)+",bootindex=1") {
		t.Fatalf("primary adapter lost its MAC or boot priority: %v", args)
	}
	for _, slot := range []uint8{1, 2} {
		port := network.VMPortID(vm.ID, slot)
		if port == vm.ID || network.MAC(port) == network.MAC(vm.ID) || network.TapName(port) == network.TapName(vm.ID) {
			t.Fatalf("adapter %d reused primary identity", slot)
		}
		netdev := "guestnet" + strconv.Itoa(int(slot))
		if !slices.Contains(args, "tap,id="+netdev+",ifname="+network.TapName(port)+",script=no,downscript=no") {
			t.Fatalf("adapter %d didn't have a distinct QEMU netdev: %v", slot, args)
		}
		for _, argument := range args {
			if strings.Contains(argument, ",netdev="+netdev+",") && strings.Contains(argument, "bootindex=") {
				t.Fatalf("secondary adapter received a boot index: %s", argument)
			}
		}
	}
	vm.SetAdditionalNetworkAdapters("")
	if vm.Version != Version || vm.Revision() != firstRevision {
		t.Fatal("removing additional adapters changed the original VM")
	}
}

func TestVMNetworkAdaptersRejectDuplicateSlotsAndMissingGeneration(t *testing.T) {
	port := VMNetworkAdapter{VMPort: network.VMPort{Slot: 2, VLAN: 191, Generation: strings.Repeat("c", 64)}}
	for _, input := range [][]VMNetworkAdapter{
		{port, port},
		{{VMPort: network.VMPort{Slot: 0, VLAN: port.VLAN, Generation: port.Generation}}},
		{{VMPort: network.VMPort{Slot: port.Slot, VLAN: port.VLAN}}},
	} {
		if _, err := NewVMAdditionalNetworkAdapters(input); err == nil {
			t.Fatalf("accepted invalid adapter list: %+v", input)
		}
	}
	var adapters VMAdditionalNetworkAdapters
	if err := json.Unmarshal([]byte(`[{"slot":1,"vlan":191,"generation":"`+port.Generation+`","typo":1}]`), &adapters); err == nil {
		t.Fatal("accepted an unknown adapter field")
	}
}
