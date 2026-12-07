//go:build linux

package compute

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"virtualization-platform/storage-engine"
)

func TestNativeRecoveryDiskInventory(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RECOVERY_DISKS") != "1" {
		t.Skip("requires qemu-img and filesystem extended attributes on Linux")
	}
	definitions, state, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	newGuest := func() (string, string) {
		t.Helper()
		id := NewID()
		dir := filepath.Join(state, recoveryStateDirectoryPrefix+id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return id, dir
	}
	createDisk := func(dir string) {
		t.Helper()
		if err := provisionDisk(t.Context(), filepath.Join(dir, "disk.qcow2"), 1); err != nil {
			t.Fatal(err)
		}
	}
	retired, retainedDir := newGuest()
	createDisk(retainedDir)
	if err := os.Mkdir(filepath.Join(definitions, RetiredDefinitions), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(definitions, RetiredDefinitions, retired+".json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 2}
	if err := provisionVMDataDisk(t.Context(), retainedDir, disk); err != nil {
		t.Fatal(err)
	}
	originalPath := filepath.Join(retainedDir, disk.fileName())
	original, err := os.ReadFile(originalPath)
	if err != nil {
		t.Fatal(err)
	}

	active, activeDir := newGuest()
	createDisk(activeDir)
	if err := os.WriteFile(filepath.Join(definitions, active+".json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	running, runningDir := newGuest()
	createDisk(runningDir)
	if err := os.Mkdir(filepath.Join(runtime, recoveryStateDirectoryPrefix+running), 0700); err != nil {
		t.Fatal(err)
	}

	linked, linkedDir := newGuest()
	private := filepath.Join(state, "private", recoveryStateDirectoryPrefix+linked)
	if err := os.MkdirAll(filepath.Dir(private), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(linkedDir, private); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, linkedDir); err != nil {
		t.Fatal(err)
	}
	// The catalog must recognize the dependent child without dereferencing
	// the intentionally absent backing file or treating it as standalone.
	child := filepath.Join(private, "disk.qcow2")
	if output, err := exec.CommandContext(t.Context(), imageTool, "create", "-u", "-f", "qcow2",
		"-F", "raw", "-b", "missing-backing", child, "1G").CombinedOutput(); err != nil {
		t.Fatalf("make dependent QCOW2: %v: %s", err, output)
	}
	suspicious := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 2}
	if err := os.Symlink(originalPath, filepath.Join(private, suspicious.fileName())); err != nil {
		t.Fatal(err)
	}

	foreignVolume := storage.RecoveryVMVolume{VMID: linked, VMVolume: storage.VMVolume{
		Ref: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}, Dataset: "tank/bbhyper-vm-" + linked,
		SizeBytes: 1 << 30, ReadOnly: true,
	}}
	rows, err := collectRecoveryDisks(t.Context(), definitions, state, runtime, []storage.RecoveryVMVolume{foreignVolume})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("expected the retired system disk, its data disk, the dependent image and a ZFS volume: %+v", rows)
	}
	for _, row := range rows {
		switch {
		case row.VMID == retired && row.DiskID == disk.ID:
			if row.Review || !row.Retired || row.SizeBytes != 2<<30 {
				t.Fatalf("lost the data disk identity or size: %+v", row)
			}
		case row.VMID == retired && row.Name == "disk.qcow2":
			if row.Review || !row.Retired || row.SizeBytes != 1<<30 {
				t.Fatalf("lost the retired system disk: %+v", row)
			}
		case row.VMID == linked && row.Name == "disk.qcow2":
			if !row.Review || row.Retired || row.SizeBytes != 1<<30 {
				t.Fatalf("did not preserve the requirement to analyse a backing chain: %+v", row)
			}
		case row.VMID == linked && row.Format == "zvol":
			if row.ZFSVolume != foreignVolume.Ref || !row.ZFSReadOnly {
				t.Fatalf("lost the ZFS identity or read-only property: %+v", row)
			}
		default:
			t.Fatalf("included a live, registered or linked disk: %+v", row)
		}
	}
	after, err := os.ReadFile(originalPath)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatalf("the discovery changed the source image: %v", err)
	}
	t.Log("BBHYPER_RECOVERY_DISK_INVENTORY_OK Discovered local disks without opening backing files or modifying the source")
}
