package agent

import (
	"context"
	"errors"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestDiskLimitsReplayAfterLostAcknowledgment(t *testing.T) {
	dir := t.TempDir()
	machine := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Existing VM", VCPUs: 1, MemoryMiB: 384, DiskGiB: 2}
	if err := compute.Save(dir, machine); err != nil {
		t.Fatal(err)
	}
	change := DiskLimitsInput{OperationID: compute.NewID(), DiskLimitsChange: DiskLimitsChange{
		Revision: machine.Revision(), Limits: compute.DiskLimits{ReadIOPS: 50, WriteBytesPerSecond: 1048576},
	}}
	var live compute.DiskLimits
	attempts := 0
	apply := func(_ context.Context, vm compute.Definition, requested compute.DiskLimits) error {
		attempts++
		if vm != machine {
			t.Fatalf("the old definition changed before QEMU was confirmed: %+v", vm)
		}
		if attempts == 1 {
			live = requested
			return errors.New("QMP response lost")
		}
		if attempts != 2 || live != requested {
			t.Fatalf("unexpected repeat of the live change: %+v", requested)
		}
		return nil
	}
	if result, err := changeDiskLimits(t.Context(), dir, machine.ID, change, apply); err != (VMError{"vm_disk_limits_unknown"}) || result != (DiskLimitsResult{}) {
		t.Fatalf("lost response was not reported for retry: %+v, %v", result, err)
	}
	result, err := changeDiskLimits(t.Context(), dir, machine.ID, change, apply)
	if err != nil || result.Limits != live || result.ID != machine.ID || result.Revision == machine.Revision() {
		t.Fatalf("retry did not acknowledge the existing live settings: %+v, %v", result, err)
	}
	saved, err := compute.Load(dir, machine.ID)
	if err != nil || saved.DiskLimits != live || saved.LastDiskLimitsID != change.OperationID || saved.Revision() != result.Revision {
		t.Fatalf("configuration does not match the confirmed settings: %+v, %v", saved, err)
	}
	if replay, err := changeDiskLimits(t.Context(), dir, machine.ID, change, apply); replay != result || err != nil || attempts != 2 {
		t.Fatalf("replayed job changed the disk again: %+v, %v", replay, err)
	}
	change.Limits.ReadIOPS++
	if _, err := changeDiskLimits(t.Context(), dir, machine.ID, change, apply); err != (VMError{"vm_disk_limits_conflict"}) {
		t.Fatalf("operation identifier was accepted for a different request: %v", err)
	}
	change.OperationID = compute.NewID()
	if _, err := changeDiskLimits(t.Context(), dir, machine.ID, change, apply); err != (VMError{"vm_revision_changed"}) {
		t.Fatalf("stale revision was accepted: %v", err)
	}
}
