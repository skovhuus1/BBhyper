package agent

import (
	"context"
	"errors"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestEditLiveMemoryReconcilesSavedTarget(t *testing.T) {
	used, total := hostMemory()
	if used == nil || total == nil || *total-*used < 256<<20 {
		t.Skip("requires Linux host memory counters and 256 MiB available")
	}

	dir := t.TempDir()
	vm := compute.Definition{
		Version: compute.Version, ID: compute.NewID(), Name: "Guest", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1,
		MemoryHotplug: compute.MemoryHotplug{BaseMiB: 384, CapacityMiB: 768},
	}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(), LiveMemoryMiB: new(uint64(512))}}
	if !request.Valid(vm.ID) {
		t.Fatal("valid live RAM request was rejected")
	}
	attempts, probes := 0, 0
	observe := func(_ context.Context, d compute.Definition) error {
		probes++
		if d.MemoryMiB != 384 {
			t.Fatalf("checked wrong running layout: %+v", d.MemoryHotplug)
		}
		return nil
	}
	apply := func(_ context.Context, d compute.Definition) error {
		attempts++
		persisted, err := compute.Load(dir, vm.ID)
		if err != nil || persisted != d || d.MemoryMiB != 512 || d.MemoryHotplug.DIMMsMiB[0] != 128 {
			t.Fatalf("memory was changed before saving the exact target: %+v %v", persisted, err)
		}
		if attempts == 1 {
			return compute.ErrMemoryHotplugPending
		}
		return nil
	}
	commit := func(_ context.Context, dir string, d compute.Definition) error {
		return compute.CommitEdit(dir, d)
	}

	if _, err := editLiveMemory(t.Context(), dir, vm, request, observe, apply, commit); err != (VMError{Code: "vm_memory_hotplug_pending"}) {
		t.Fatalf("partially applied change was not eligible for retry: %v", err)
	}
	saved, err := compute.Load(dir, vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := editLiveMemory(t.Context(), dir, saved, request, observe, apply, commit)
	if err != nil || result.Revision != saved.Revision() || attempts != 2 || probes != 1 {
		t.Fatalf("retry did not reconcile the saved layout: %+v, %v, %d attempts, %d probes", result, err, attempts, probes)
	}
	request.LiveMemoryMiB = new(uint64(640))
	if _, err := editLiveMemory(t.Context(), dir, saved, request, observe, apply, commit); !errors.Is(err, VMError{Code: "vm_edit_conflict"}) {
		t.Fatalf("operation identifier was reused with a different value: %v", err)
	}
}
