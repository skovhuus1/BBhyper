package agent

import (
	"errors"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestVMCreationCanReplayTheSameDefinition(t *testing.T) {
	dir := t.TempDir()
	machine := (VMRequest{Name: "CI guest", VCPUs: 1, MemoryMiB: 128, DiskGiB: 2}).Definition(compute.NewID())
	if err := persistVM(dir, machine); err != nil {
		t.Fatal(err)
	}
	if err := persistVM(dir, machine); err != nil {
		t.Fatalf("replayed create: %v", err)
	}
	conflict := machine
	conflict.MemoryMiB *= 2
	var failure VMError
	if err := persistVM(dir, conflict); !errors.As(err, &failure) || failure.Code != "vm_definition_conflict" {
		t.Fatalf("conflicting create: %v", err)
	}
	saved, err := compute.Load(dir, machine.ID)
	if err != nil || saved != machine {
		t.Fatalf("original definition was replaced: %v, %v", saved, err)
	}
}

func TestVMCreationPersistsWindowsCompatibleHardware(t *testing.T) {
	dir := t.TempDir()
	id := compute.NewID()
	request := VMRequest{Name: "Windows Server", VCPUs: 2, MemoryMiB: 4096, DiskGiB: 64, DiskBus: compute.DiskBusSATA, ModernCPU: true}
	if !request.Valid(id) {
		t.Fatal("the Windows-compatible request was rejected")
	}
	if err := persistVM(dir, request.Definition(id)); err != nil {
		t.Fatal(err)
	}
	saved, err := compute.Load(dir, id)
	if err != nil || saved.DiskBus != compute.DiskBusSATA || !saved.ModernCPU {
		t.Fatalf("the VM lost its selected hardware: %+v, %v", saved, err)
	}
	request.DiskBus = "unknown"
	if request.Valid(id) {
		t.Fatal("an unsupported system disk controller was accepted")
	}
}
