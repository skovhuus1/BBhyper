package agent

import (
	"context"
	"errors"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestDiskResizeReconcilesAChangeWithoutAnAcknowledgment(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Disk grow fixture",
		VCPUs: 1, MemoryMiB: 512, DiskGiB: 2}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	request := DiskResizeInput{OperationID: compute.NewID(), DiskResize: DiskResize{Revision: vm.Revision(), DiskGiB: 4}}
	actual, writes := vm.DiskGiB, 0
	resize := func(_ context.Context, current compute.Definition, target uint64) error {
		if current.Revision() != vm.Revision() || target != request.DiskGiB {
			t.Fatalf("unexpected resize: %v, %d", current, target)
		}
		if actual == target {
			return nil
		}
		actual = target
		writes++
		return errors.New("QMP reply was lost")
	}
	first, err := resizeVMDefinition(t.Context(), dir, vm.ID, request, resize)
	if err != (VMError{"vm_disk_resize_unknown"}) || first != (DiskResizeResult{}) {
		t.Fatalf("unconfirmed resize: %v, %v", first, err)
	}
	unchanged, err := compute.Load(dir, vm.ID)
	if err != nil || unchanged != vm {
		t.Fatalf("unconfirmed growth changed the configuration: %v, %v", unchanged, err)
	}
	confirmed, err := resizeVMDefinition(t.Context(), dir, vm.ID, request, resize)
	if err != nil || confirmed.ID != vm.ID || confirmed.DiskGiB != actual || confirmed.Revision == request.Revision {
		t.Fatalf("resume did not commit the observed growth: %v, %v", confirmed, err)
	}
	for range 2 {
		replayed, err := resizeVMDefinition(t.Context(), dir, vm.ID, request, resize)
		if err != nil || replayed != confirmed || writes != 1 {
			t.Fatalf("replay changed the result or disk: %v, writes=%d, %v", replayed, writes, err)
		}
	}
	conflict := request
	conflict.DiskGiB++
	if _, err := resizeVMDefinition(t.Context(), dir, vm.ID, conflict, resize); err != (VMError{"vm_disk_resize_conflict"}) {
		t.Fatalf("reuse of the operation identifier: %v", err)
	}
	conflict.OperationID = compute.NewID()
	if _, err := resizeVMDefinition(t.Context(), dir, vm.ID, conflict, resize); err != (VMError{"vm_revision_changed"}) {
		t.Fatalf("resize based on the old revision: %v", err)
	}
}
