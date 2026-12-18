package compute

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestRestoreGuestProfiles(t *testing.T) {
	for _, modern := range []bool{false, true} {
		src := Definition{Version: Version, ID: NewID(), Name: "Source", VCPUs: 2, DiskGiB: 64,
			MemoryMiB: 4096, ModernCPU: modern, DiskBus: DiskBusSATA, DataDiskController: true, GuestAgentEnabled: true}
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		point := &backup.Point{RecoveryPoint: backup.RecoveryPoint{Manifest: backup.Manifest{
			VMID: src.ID, VirtualBytes: src.SystemDiskBytes(), Definition: raw,
		}}}
		clone, cloneErr := snapshotRestoreDefinition(src, FilesystemSnapshotRestoreRequest{VMID: NewID(), Name: "Copy"})
		restored, restoreErr := backupRestoreDefinition(point, BackupRestoreOptions{VMID: NewID()}, "")
		if modern && !VMModernCPUAvailable() {
			if !errors.Is(cloneErr, ErrModernCPUUnavailable) || !errors.Is(restoreErr, ErrModernCPUUnavailable) {
				t.Fatal(cloneErr, restoreErr)
			}
			continue
		}
		if cloneErr != nil || restoreErr != nil {
			t.Fatal(cloneErr, restoreErr)
		}
		for _, vm := range []Definition{clone, restored} {
			if vm.ID == src.ID || vm.ModernCPU != modern || !vm.DataDiskController || vm.DiskBus != DiskBusSATA {
				t.Fatalf("incorrect restored profile: %+v", vm)
			}
			args, err := qemuArguments(vm, "/tmp/test.qcow2", "/tmp/test.sock", "", "kvm")
			if err != nil || strings.Contains(strings.Join(args, " "), "+sse4.2,+popcnt,enforce") != modern {
				t.Fatalf("wrong QEMU profile: %v %v", err, args)
			}
		}
	}
	if !backup.RestoreFailure(backupRestoreError(ErrModernCPUUnavailable)) ||
		!FilesystemSnapshotRestoreFailure(filesystemRestoreError(ErrModernCPUUnavailable)) {
		t.Fatal("CPU incompatibility lost in host response")
	}
}
