//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"virtualization-platform/storage-engine"
)

func TestNativeRecoveryDisksFromImportedZFS(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with OpenZFS")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	run := func(tool string, arguments ...string) string {
		t.Helper()
		output, err := exec.CommandContext(ctx, tool, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, arguments[0], err, output)
		}
		return strings.TrimSpace(string(output))
	}
	directory := t.TempDir()
	first, second := filepath.Join(directory, "first.img"), filepath.Join(directory, "second.img")
	run("truncate", "-s", "3G", first, second)
	vmID := NewID()
	pool := "bbh-recovery-" + vmID[:8]
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, "mirror", first, second)
	t.Cleanup(func() {
		if _, err := exec.Command("zpool", "list", "-H", "-o", "guid", pool).Output(); err == nil {
			if output, err := exec.Command("zpool", "export", pool).CombinedOutput(); err != nil {
				t.Errorf("export the disposable pool: %v: %s", err, output)
			}
		}
	})
	poolGUID := run("zpool", "get", "-Hp", "-o", "value", "guid", pool)
	volume, err := storage.CreateVMVolume(ctx, vmID, poolGUID, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := storage.OpenVMVolumeDevice(ctx, vmID, volume.Ref, volume.SizeBytes)
	if err != nil {
		t.Fatal(err)
	}
	marker := bytes.Repeat([]byte{0x36}, 4096)
	if _, err := disk.WriteAt(marker, 1<<20); err != nil {
		_ = disk.Close()
		t.Fatal(err)
	}
	if err := disk.Sync(); err != nil {
		_ = disk.Close()
		t.Fatal(err)
	}
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := volume.Dataset + "@before-import"
	run("zfs", "snapshot", snapshot)
	snapshotGUID := run("zfs", "get", "-Hp", "-o", "value", "guid", snapshot)
	// The migration tag survives a completed move. Its presence does not
	// prove which copy is current after loss of the VM's configuration.
	run("zfs", "set", "org.bbhyper:vm-copy="+NewID(), volume.Dataset)
	run("zpool", "export", pool)
	run("zpool", "import", "-N", "-o", "readonly=on", "-o", "cachefile=none", "-d", directory, poolGUID)
	volumes, zfsState := storage.ObserveVMRecoveryVolumes(ctx)
	if zfsState != "available" {
		t.Fatalf("the imported volume inventory is %s", zfsState)
	}
	definitions, states, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	disks, err := collectRecoveryDisks(ctx, definitions, states, runtime, volumes)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(disks, func(disk RecoveryDisk) bool { return disk.VMID == vmID })
	if index < 0 {
		t.Fatalf("did not find the imported volume: %+v", disks)
	}
	item := disks[index]
	if item.ZFSVolume != volume.Ref || item.Name != volume.Dataset || item.SizeBytes != volume.SizeBytes ||
		!item.ZFSReadOnly || !item.Review {
		t.Fatalf("incorrect imported volume identity or access state: %+v", item)
	}
	if run("zpool", "get", "-Hp", "-o", "value", "readonly", pool) != "on" ||
		run("zfs", "get", "-Hp", "-o", "value", "guid", snapshot) != snapshotGUID {
		t.Fatal("reading recovery disks changed the pool access state or snapshot identity")
	}
	file, err := storage.OpenVMVolumeForRead(ctx, vmID, item.ZFSVolume, item.SizeBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	observed := make([]byte, len(marker))
	if _, err := file.ReadAt(observed, 1<<20); err != nil || !bytes.Equal(observed, marker) {
		t.Fatalf("the recovered volume did not preserve the disk data: %v", err)
	}
	t.Log("BBHYPER_RECOVERY_IMPORTED_ZFS_OK Discovered a read-only imported disk with the original pool, volume, snapshot and data")

	vm := Definition{Version: Version, ID: NewID(), Name: "Recovered ZFS guest", VCPUs: 1, MemoryMiB: 192}
	source := RecoverySystemDisk{VMID: vmID, ZFSVolume: item.ZFSVolume, ExpectedRevision: item.Revision, ExpectedBytes: item.SizeBytes}
	if _, err := reconstructVM(ctx, vm, source, definitions, states, runtime); !errors.Is(err, ErrRecoverySourceReview) {
		t.Fatalf("a migration record was accepted without explicit confirmation: %v", err)
	}
	source.ConfirmMigrationRecord = true
	source.ExpectedBytes++
	if _, err := reconstructVM(ctx, vm, source, definitions, states, runtime); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("reconstruction accepted a different ZFS volume capacity: %v", err)
	}
	source.ExpectedBytes--
	reconstructed, err := reconstructVM(ctx, vm, source, definitions, states, runtime)
	if err != nil {
		t.Fatal(err)
	}
	if reconstructed.HasConnectedNetworkAdapters() || reconstructed.ZFSVolume.Valid() ||
		reconstructed.ImportedDisk.SourceFormat != "raw" || reconstructed.SystemDiskBytes() != item.SizeBytes {
		t.Fatalf("unexpected reconstruction from ZFS: %+v", reconstructed)
	}
	copy := filepath.Join(states, "private", "bbhyper-guest-"+vm.ID, "disk.qcow2")
	run("qemu-io", "-r", "-f", "qcow2", "-c", "read -P 0x36 1M 4k", copy)
	if run("zpool", "get", "-Hp", "-o", "value", "readonly", pool) != "on" ||
		run("zfs", "get", "-Hp", "-o", "value", "guid", snapshot) != snapshotGUID {
		t.Fatal("reconstruction changed the pool access state or snapshot identity")
	}
	t.Log("BBHYPER_RECOVERY_ZFS_COPY_OK Copied a confirmed ZFS disk into a disconnected VM without changing its source")
}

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
