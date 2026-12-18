package compute

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// Boot the actual definitions produced by both restoration paths. A direct
// kernel and initramfs isolate guest-visible CPU and hotplug from disk content.
func TestNativeRestoredGuestHardware(t *testing.T) {
	kernel, initrd := os.Getenv("BBHYPER_TEST_DATA_DISK_KERNEL"), os.Getenv("BBHYPER_TEST_DATA_DISK_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires the Linux hotplug fixture and KVM")
	}
	for _, modern := range []bool{false, true} {
		profile, marker := "standard", "BBH_PROFILE_STANDARD"
		if modern {
			profile, marker = "modern", "BBH_PROFILE_MODERN"
		}
		for _, source := range []string{"snapshot", "backup"} {
			t.Run(source+"/"+profile, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
				defer cancel()
				src := Definition{Version: Version, ID: NewID(), Name: "Guest before restore", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1,
					ModernCPU: modern, DataDiskController: true}
				var guest Definition
				var err error
				if source == "snapshot" {
					guest, err = snapshotRestoreDefinition(src, FilesystemSnapshotRestoreRequest{VMID: NewID(), Name: "Restored guest"})
				} else {
					raw, e := json.Marshal(src)
					if e != nil {
						t.Fatal(e)
					}
					point := &backup.Point{RecoveryPoint: backup.RecoveryPoint{Manifest: backup.Manifest{
						VMID: src.ID, VirtualBytes: src.SystemDiskBytes(), Definition: raw,
					}}}
					guest, err = backupRestoreDefinition(point, BackupRestoreOptions{VMID: NewID()}, "")
				}
				if err != nil {
					t.Fatal(err)
				}
				if guest.ModernCPU != modern || !guest.DataDiskController {
					t.Fatal("restore changed guest hardware")
				}
				root, definitions := t.TempDir(), t.TempDir()
				state := filepath.Join(root, "bbhyper-guest-"+guest.ID)
				if err := os.Mkdir(state, 0700); err != nil {
					t.Fatal(err)
				}
				if err := Save(definitions, guest); err != nil {
					t.Fatal(err)
				}
				runDataDiskProbe(t, ctx, guest, kernel, initrd, state, func(socket string, serial *bufio.Scanner) string {
					boot := waitDataDiskProbe(t, serial, marker)
					if waitDataDiskProbe(t, serial, "BBH_DISK_WAITING") != boot {
						t.Fatal("unexpected guest reboot")
					}
					disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
					saved, err := attachLocalVMDataDisk(ctx, definitions, root, socket, guest, disk, "running")
					if err != nil {
						t.Fatal(err)
					}
					if waitDataDiskProbe(t, serial, "BBH_DISK_DATA_WRITTEN") != boot {
						t.Fatal("disk attachment rebooted the restored guest")
					}
					if _, err := snapshotRestoreDefinition(saved, FilesystemSnapshotRestoreRequest{VMID: NewID(), Name: "Unsafe copy"}); !errors.Is(err, errFilesystemRestoreUnsupported) {
						t.Fatal("snapshot accepted after attaching data disk", err)
					}
					t.Logf("%s, guest wrote hotplugged data disk on the same boot", marker)
					return boot
				})
			})
		}
	}
}
