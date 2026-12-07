package agent

import (
	"context"
	"runtime"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestPlanCPUHotplugCapacityPreservesSocketsAndThreads(t *testing.T) {
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "CPU capacity VM",
		VCPUs: 2, CPUTopology: compute.CPUTopology{Sockets: 2, Cores: 1, Threads: 1}, MemoryMiB: 384, DiskGiB: 1}
	for _, request := range []uint{1, 3, 10} {
		if _, err := planCPUHotplugCapacity(vm, request, 8); err == nil {
			t.Fatalf("invalid CPU capacity %d was accepted", request)
		}
	}
	planned, err := planCPUHotplugCapacity(vm, 6, 8)
	if err != nil || planned.CPUHotplugCapacity != 6 || planned.VCPUs != 2 ||
		planned.CPUTopology != (compute.CPUTopology{Sockets: 2, Cores: 3, Threads: 1}) {
		t.Fatalf("unexpected capacity and topology: %+v, %v", planned, err)
	}
	disabled, err := planCPUHotplugCapacity(planned, 0, 8)
	if err != nil || disabled.CPUHotplugCapacity != 0 || disabled.CPUTopology != vm.CPUTopology {
		t.Fatalf("removing the reservation did not restore the topology of the active CPUs: %+v, %v", disabled, err)
	}
}

func TestEditLiveCPUsRetriesTheSavedTarget(t *testing.T) {
	if runtime.NumCPU() < 2 {
		t.Skip("the CPU expansion probe requires two available host CPUs")
	}
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "CPU expansion VM",
		VCPUs: 1, CPUHotplugCapacity: 2, MemoryMiB: 256, DiskGiB: 1}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(), LiveVCPUs: new(uint(2))}}
	probeCalls := 0
	observe := func(_ context.Context, current compute.Definition) error {
		probeCalls++
		if current.VCPUs != 1 {
			t.Fatalf("preflight received the proposed instead of running count: %+v", current)
		}
		return nil
	}
	applyCalls := 0
	apply := func(_ context.Context, next compute.Definition) error {
		applyCalls++
		persisted, err := compute.Load(dir, vm.ID)
		if err != nil || persisted != next || next.VCPUs != 2 || next.LastEditID != input.OperationID {
			t.Fatalf("the target was not persisted before QEMU: %+v, %v", persisted, err)
		}
		if applyCalls == 1 {
			return compute.ErrCPUHotplugPending
		}
		return nil
	}
	if _, err := editLiveCPUs(t.Context(), dir, vm, input, observe, apply); err != (VMError{Code: "vm_cpu_hotplug_pending"}) {
		t.Fatalf("expected a retryable pending result after the interruption: %v", err)
	}
	persisted, err := compute.Load(dir, vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := editLiveCPUs(t.Context(), dir, persisted, input, observe, apply)
	if err != nil || result.Revision != persisted.Revision() || probeCalls != 1 || applyCalls != 2 {
		t.Fatalf("the retry did not confirm the same expansion: %+v, %v", result, err)
	}
	input.LiveVCPUs = new(uint(1))
	if _, err := editLiveCPUs(t.Context(), dir, persisted, input, observe, apply); err != (VMError{Code: "vm_edit_conflict"}) {
		t.Fatalf("reused operation ID accepted a different CPU target: %v", err)
	}
}

func TestReservedCPUTopologyRequiresTheExpectedCapacity(t *testing.T) {
	id := compute.NewID()
	vm := compute.Definition{Version: compute.Version, ID: id, Name: "CPU capacity VM",
		VCPUs: 2, CPUHotplugCapacity: 6, MemoryMiB: 384, DiskGiB: 1}
	request := VMEdit{Revision: vm.Revision(), Name: vm.Name, VCPUs: vm.VCPUs, MemoryMiB: vm.MemoryMiB,
		CPUTopology: &compute.CPUTopology{Sockets: 2, Cores: 3, Threads: 1}}
	if request.Valid(id) {
		t.Fatal("an existing caller must still specify a topology that matches its active vCPUs")
	}
	request.ExpectedCPUHotplugCapacity = new(uint(6))
	if !request.Valid(id) {
		t.Fatal("the reserved vCPU capacity was not considered in validation")
	}
	request.ExpectedCPUHotplugCapacity = new(uint(8))
	if request.Valid(id) {
		t.Fatal("an incompatible topology was validated against a different reservation")
	}
}
