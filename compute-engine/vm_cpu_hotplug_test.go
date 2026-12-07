package compute

import (
	"errors"
	"testing"
)

func TestVMCPUHotplugTopology(t *testing.T) {
	vm := Definition{VCPUs: 2, CPUTopology: CPUTopology{Sockets: 1, Cores: 2, Threads: 1}}
	if got := vm.qemuSMP(); got != "2,sockets=1,cores=2,threads=1" || !vm.ValidCPUTopology() {
		t.Fatalf("existing VM topology changed: %q", got)
	}
	vm.CPUHotplugCapacity = 8
	if vm.ValidCPUTopology() {
		t.Fatal("configured topology does not cover the reserved vCPU slots")
	}
	vm.CPUTopology = CPUTopology{Sockets: 2, Cores: 4, Threads: 1}
	if got := vm.qemuSMP(); got != "cpus=2,maxcpus=8,sockets=2,cores=4,threads=1" || !vm.ValidCPUTopology() {
		t.Fatalf("reserved sockets do not match QEMU topology: %q", got)
	}
	vm.VCPUs = 4
	if got := vm.qemuSMP(); got != "cpus=4,maxcpus=8,sockets=2,cores=4,threads=1" {
		t.Fatalf("growing the VM changed its reserved layout: %q", got)
	}
	vm.VCPUs = 9
	if vm.ValidCPUTopology() {
		t.Fatal("the active CPU count exceeded the reserved capacity")
	}
}

func TestVMCPUHotplugDeterministicSlots(t *testing.T) {
	slot := func(core int, path string) qmpCPUSlot {
		return qmpCPUSlot{Type: "qemu64-x86_64-cpu", VCPUs: 1,
			Path: path, Properties: map[string]int{"core-id": core, "socket-id": 0, "thread-id": 0}}
	}
	slots := []qmpCPUSlot{slot(2, ""), slot(0, "core-0"), slot(1, "")}
	active, err := sortCPUHotplugSlots(slots, 3)
	if err != nil || active != 1 || slots[1].Properties["core-id"] != 1 {
		t.Fatalf("cannot find the next QEMU vCPU slot: %v, %d, %v", slots, active, err)
	}
	slots[2].Path = "unexpected-core-2"
	if _, err := sortCPUHotplugSlots(slots, 3); !errors.Is(err, ErrCPUHotplugConflict) {
		t.Fatalf("accepted non-sequential active vCPUs: %v", err)
	}
	slots[2] = slot(1, "")
	if _, err := sortCPUHotplugSlots(slots, 3); !errors.Is(err, ErrCPUHotplugUnsupported) {
		t.Fatalf("accepted duplicate CPU slots: %v", err)
	}
}
