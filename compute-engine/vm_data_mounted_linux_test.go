package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeRestoreVMWithMountedDataDisks(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MOUNTED_DATA_DISKS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with the BBHyper VM unit, loop mounts and QEMU")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	run := func(tool string, arguments ...string) string {
		t.Helper()
		output, err := exec.CommandContext(ctx, tool, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", tool, arguments, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	const compute = "/usr/lib/bbhyper/bbhyper-compute"
	if !mountedVMDataReady() {
		t.Fatal("install the candidate VM disk broker and VM units before running this test")
	}
	base := t.TempDir()
	first, other := filepath.Join(base, "destination.img"), filepath.Join(base, "replacement.img")
	for _, image := range []string{first, other} {
		run("truncate", "-s", "512M", image)
		run("mkfs.ext4", "-F", "-q", image)
	}
	id := NewID()
	mount := "/mnt/bbhyper-backup-volumes/test-" + id[:8]
	if err := os.Mkdir(mount, 0700); err != nil {
		t.Fatal(err)
	}
	mounted := false
	t.Cleanup(func() {
		if mounted {
			_ = exec.Command("umount", mount).Run()
		}
		_ = os.Remove(mount)
	})
	mountImage := func(image string) {
		t.Helper()
		run("mount", "-o", "loop", image, mount)
		mounted = true
	}
	unmount := func() {
		t.Helper()
		run("umount", mount)
		mounted = false
	}
	mountImage(first)
	var choices []backup.LocalBackupStorage
	if err := json.Unmarshal([]byte(run(compute, "backup", "restore-data-stores")), &choices); err != nil {
		t.Fatal(err)
	}
	store := slices.IndexFunc(choices, func(store backup.LocalBackupStorage) bool {
		return store.Name == filepath.Base(mount)
	})
	if store < 0 {
		t.Fatalf("the mounted test datastore was not offered: %+v", choices)
	}
	storeID := choices[store].ID

	t.Run("provision-selected-mount", func(t *testing.T) {
		vm := Definition{Version: Version, ID: NewID(), Name: "Mounted data disk", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, DataDiskController: true}
		generation := strings.Repeat("a", 64)
		disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1, StorageID: storeID, StorageGeneration: generation}
		definitions := t.TempDir()
		if err := Save(definitions, vm); err != nil {
			t.Fatal(err)
		}
		saved, err := recordLocalVMDataDisk(ctx, definitions, "", vm, disk)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := RemoveMountedVMDataDisks(ctx, saved); err != nil {
				t.Error(err)
			}
		}()
		path := filepath.Join(mount, ".bbhyper-vm-data-disks", vm.ID+"-"+generation, disk.fileName())
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := recordLocalVMDataDisk(ctx, definitions, "", saved, disk); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Fatalf("replay changed the existing image: %v", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, err := recordLocalVMDataDisk(ctx, definitions, "", saved, disk); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("retry must fail after the registered disk goes missing, got %v", err)
		}
	})

	path := filepath.Join(base, "backup")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	source := Definition{Version: Version, ID: NewID(), Name: "Mounted data restore", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, DataDiskController: true}
	source.DataDisks[0] = VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
	source.DataDisks[2] = VMDataDisk{ID: NewID(), Slot: 3, SizeGiB: 1}
	point, raw := stageMountedDataTestBackup(t, ctx, path, source)

	unit := "bbhyper-vm@" + id + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = os.Remove(filepath.Join(DefinitionsDir, id+".json"))
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
	})
	restore := []string{"backup", "restore", "--repository", path, "--id", point.Manifest.ID,
		"--expect-manifest", point.SHA256, "--vm-id", id, "--data-storage-id", storeID}
	var machine Definition
	if err := json.Unmarshal([]byte(run(compute, restore...)), &machine); err != nil {
		t.Fatal(err)
	}
	layout, err := InspectVMState("/var/lib", id)
	if err != nil || !layout.Disk {
		t.Fatalf("the system disk is missing: %+v, %v", layout, err)
	}
	directory := filepath.Join(mount, ".bbhyper-vm-data-disks", id)
	var originals [MaxVMDataDiskSlots]os.FileInfo
	for slot, disk := range machine.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		if disk.StorageID != storeID || disk.ID == source.DataDisks[slot].ID {
			t.Fatalf("unexpected disk placement: %+v", disk)
		}
		if _, err := os.Stat(filepath.Join(layout.directoryPath, disk.fileName())); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected locally staged data disk: %v", err)
		}
		image := filepath.Join(directory, disk.fileName())
		run(imageTool, "compare", "-f", "raw", "-F", "qcow2", raw[slot], image)
		originals[slot], err = os.Stat(image)
		if err != nil {
			t.Fatal(err)
		}
	}
	run(compute, restore...)
	run(compute, "start", id)
	awaitGuestSerial(t, ctx, SerialSocketPath(id))
	if err := withMonitor(ctx, SocketPath(id), func(monitor *qmp) error {
		for _, disk := range machine.DataDisks {
			if disk == (VMDataDisk{}) {
				continue
			}
			layout, err := monitor.dataDiskLayout(disk)
			if err != nil || !layout.attached {
				return fmt.Errorf("data disk %d is missing from QEMU: %v", disk.Slot, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run("systemctl", "stop", unit)
	// The cold backup reads the disks through their mounted datastore identity.
	var saved backup.RecoveryPoint
	if err := json.Unmarshal([]byte(run(compute, "backup", "create", "--repository", path, "--vm-id", id)), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Manifest.VerifiedDiskLayout().DataDisks) != 2 {
		t.Fatal("the new backup did not contain both mounted data disks")
	}
	run(compute, "backup", "verify", "--repository", path, "--id", saved.Manifest.ID, "--expect-manifest", saved.SHA256)

	unmount()
	mountImage(other)
	if out, err := exec.CommandContext(ctx, compute, "start", id).CombinedOutput(); err == nil {
		t.Fatalf("the VM started on a replacement filesystem: %s", out)
	}
	run("systemctl", "stop", unit)
	if _, err := os.Stat(filepath.Join(mount, ".bbhyper-vm-data-disks")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the replacement filesystem acquired VM files: %v", err)
	}
	unmount()
	mountImage(first)
	run(compute, "start", id)
	awaitGuestSerial(t, ctx, SerialSocketPath(id))
	run("systemctl", "stop", unit)
	for slot, disk := range machine.DataDisks {
		if disk != (VMDataDisk{}) {
			after, err := os.Stat(filepath.Join(directory, disk.fileName()))
			if err != nil || !os.SameFile(originals[slot], after) {
				t.Fatalf("remount or replay substituted disk %d: %v", disk.Slot, err)
			}
		}
	}

	if err := RemoveMountedVMDataDisks(ctx, machine); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMountedVMDataDisks(ctx, machine); err != nil {
		t.Fatalf("retry of mounted disk removal failed: %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mounted disk directory still present: %v", err)
	}
	t.Log("BBHYPER_NATIVE_RESTORED_MOUNTED_VM_DATA_DISKS_OK")
}

func stageMountedDataTestBackup(t *testing.T, ctx context.Context, path string, source Definition) (backup.RecoveryPoint, [MaxVMDataDiskSlots]string) {
	t.Helper()
	run := func(tool string, arguments ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, tool, arguments...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", tool, arguments, err, output)
		}
	}
	if err := backup.Initialize(path); err != nil {
		t.Fatal(err)
	}
	repository, err := backup.OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	pointID := NewID()
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	work := t.TempDir()
	boot := filepath.Join(work, "boot.raw")
	if fixture := os.Getenv("BBHYPER_TEST_MOUNTED_BOOT"); fixture != "" {
		data, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(boot, data, 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		buildGuestBoot(t, boot)
	}
	run("truncate", "-s", "1G", boot)
	writeQCOW := func(raw, name string) backup.File {
		t.Helper()
		target := filepath.Join(work, name)
		run(imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, target)
		file, err := os.Open(target)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if err := copyBackupFile(ctx, stage.Root(), name, file, info.Size()); err != nil {
			t.Fatal(err)
		}
		entry, err := stage.Fingerprint(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	indexed := os.Getenv("BBHYPER_TEST_MOUNTED_INDEXED_DATA") == "1"
	version := backup.Version
	chunked := make(map[string]backup.ChunkedDataDisk)
	var files []backup.File
	if indexed {
		version = backup.MultiDiskVersion
		file, err := os.Open(boot)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := stage.WriteChunkedDisk(ctx, source.ID, source.SystemDiskBytes(), file, nil, nil)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, entry)
	} else {
		files = append(files, writeQCOW(boot, backup.DiskName))
	}
	var raw [MaxVMDataDiskSlots]string
	for slot, disk := range source.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		raw[slot] = filepath.Join(work, disk.ID+".raw")
		if err := os.WriteFile(raw[slot], fmt.Appendf(nil, "BBHyper guest %s data at SCSI slot %d", source.ID, disk.Slot), 0600); err != nil {
			t.Fatal(err)
		}
		run("truncate", "-s", "1G", raw[slot])
		if indexed && len(chunked) == 0 {
			file, err := os.Open(raw[slot])
			if err != nil {
				t.Fatal(err)
			}
			entry, stored, err := stage.WriteChunkedDataDisk(ctx, source.ID, disk.ID, disk.SizeGiB<<30, file, nil, nil)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			chunked[disk.ID] = backup.ChunkedDataDisk{VirtualBytes: disk.SizeGiB << 30,
				ChunkedDisk: backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stored}}
			files = append(files, entry)
		} else {
			files = append(files, writeQCOW(raw[slot], disk.fileName()))
		}
	}
	metadata, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(backup.Manifest{
		Version: version, ID: pointID, VMID: source.ID, CreatedAt: time.Now().UTC(),
		Definition: metadata, VirtualBytes: source.SystemDiskBytes(), Files: files, ChunkedDataDisks: chunked,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	return point, raw
}
