package compute

import (
	"errors"
	"testing"
)

func TestRestoredHardware(t *testing.T) {
	src := Definition{Version: Version, ID: NewID(), Name: "Source", VCPUs: 2, DiskGiB: 64,
		GuestAgentEnabled: true, MemoryMiB: 4096, DiskBus: DiskBusSATA, DataDiskController: true}
	for _, modern := range []bool{false, true} {
		src.ModernCPU = modern
		if err := src.Validate(); err != nil {
			t.Fatal(err)
		}
		for _, supported := range []bool{false, true} {
			id := NewID()
			got, err := restoredHardware(src, id, "Copy", func() bool { return supported })
			if modern && !supported {
				if !errors.Is(err, ErrModernCPUUnavailable) {
					t.Fatalf("unsupported CPU was downgraded: %v", err)
				}
				continue
			}
			if err != nil || got.Validate() != nil || got.ID != id || got.Name != "Copy" || got.ModernCPU != modern ||
				!got.DataDiskController || got.DiskBus != DiskBusSATA || !got.GuestAgentEnabled || !supportsSnapshotRestore(got) {
				t.Fatalf("restore changed guest hardware: %+v, %v", got, err)
			}
		}
	}
	src.DataDisks[0] = VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 4}
	if supportsSnapshotRestore(src) {
		t.Fatal("system-only snapshot cannot include a later data disk")
	}
}
