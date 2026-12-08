package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func TestNativeMountedReplacementRecoversAfterDefinition(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MOUNTED_DATA_DISKS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with loop mounts and QEMU")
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
	base := t.TempDir()
	image := filepath.Join(base, "destination.img")
	run("truncate", "-s", "512M", image)
	run("mkfs.ext4", "-F", "-q", image)
	id := NewID()
	mount := "/mnt/bbhyper-backup-volumes/test-replace-" + id[:8]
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
	run("mount", "-o", "loop", image, mount)
	mounted = true
	choices, err := backup.VMDataStoreChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var storeID string
	for _, item := range choices {
		if item.Name == filepath.Base(mount) {
			storeID = item.ID
		}
	}
	if storeID == "" {
		t.Fatal("test datastore is not available")
	}

	source := Definition{Version: Version, ID: NewID(), Name: "Mounted replacement target", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, DataDiskController: true}
	source.DataDisks[0] = VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
	source.DataDisks[2] = VMDataDisk{ID: NewID(), Slot: 3, SizeGiB: 1}
	from := func(source Definition) (*backup.Point, [MaxVMDataDiskSlots]string, string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "repository")
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		p, raw := stageMountedDataTestBackup(t, ctx, path, source)
		repo, err := backup.OpenRepository(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(repo.Close)
		return backupRestorePoint(t, repo, p.Manifest.ID), raw, path
	}
	oldPoint, oldRaw, _ := from(source)
	definitions, states := t.TempDir(), t.TempDir()
	current, err := restoreLocalVMBackup(ctx, oldPoint, BackupRestoreOptions{VMID: id, DataStorageID: storeID}, definitions, states, "")
	if err != nil {
		t.Fatal(err)
	}

	source.ID = NewID()
	source.DataDisks[0].ID = NewID()
	source.DataDisks[2] = VMDataDisk{}
	source.DataDisks[4] = VMDataDisk{ID: NewID(), Slot: 5, SizeGiB: 1}
	point, raw, repo := from(source)
	options := BackupRestoreOptions{VMID: id, ReplaceRevision: current.Revision(), ConfirmName: current.Name}
	request, err := backupReplacementIdentity(options, point.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := backupRestoreDefinition(point, options, "")
	if err != nil {
		t.Fatal(err)
	}
	replacement.DataDisks = replacementDataPlacement(replacement.DataDisks, current.DataDisks, request)
	retirements, err := captureMountedDataRetirements(ctx, current)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := prepareMountedDataTargets(ctx, replacement, request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = targets.close() }()
	guest, stage := backupReplacementPaths(filepath.Join(states, "private"), id)
	replacement, err = stageImportedDisk(replacement, request, stage, func(stage string) (DiskConversion, error) {
		return restoreBackupFiles(ctx, point, replacement, stage, true, targets)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := targets.publish(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	oldID, err := backupReplacementDirectoryID(guest)
	if err != nil {
		t.Fatal(err)
	}
	newID, err := backupReplacementDirectoryID(stage)
	if err != nil {
		t.Fatal(err)
	}
	journal := backupReplacement{Request: request, PreviousRevision: current.Revision(), RestoredRevision: replacement.Revision(),
		Previous: oldID, Restored: newID, MountedRetirements: retirements}
	if err := writePrivateJobRecord(definitions, backupReplacementName(id), journal); err != nil {
		t.Fatal(err)
	}
	var saved backupReplacement
	if err := readPrivateJobRecord(definitions, backupReplacementName(id), &saved); err != nil {
		t.Fatal(err)
	}
	if err := validateMountedDataRetirements(saved, current, replacement, false); err != nil {
		t.Fatal(err)
	}
	corrupted := saved
	corrupted.MountedRetirements = nil
	if err := validateMountedDataRetirements(corrupted, current, replacement, false); !errors.Is(err, ErrVMStateLayout) {
		t.Fatalf("journal lost the old mounted generation: %v", err)
	}
	root := filepath.Join(mount, ".bbhyper-vm-data-disks")
	oldDirectory := filepath.Join(root, id)
	newDirectory := filepath.Join(root, replacement.DataDisks[0].mountedLocation().directory(id))
	run(imageTool, "compare", "-f", "raw", "-F", "qcow2", oldRaw[0], filepath.Join(oldDirectory, current.DataDisks[0].fileName()))
	run(imageTool, "compare", "-f", "raw", "-F", "qcow2", raw[0], filepath.Join(newDirectory, replacement.DataDisks[0].fileName()))

	// Model an interruption immediately after the new definition was persisted.
	if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, guest, unix.RENAME_EXCHANGE); err != nil {
		t.Fatal(err)
	}
	if err := writeDefinition(definitions, replacement, true); err != nil {
		t.Fatal(err)
	}
	if err := targets.close(); err != nil {
		t.Fatal(err)
	}
	targets = nil
	run("umount", mount)
	mounted = false
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	if _, err := finishBackupReplacement(ctx, id, definitions, guest, stage, saved, stopped); !errors.Is(err, backup.ErrLocalBackupStorage) {
		t.Fatalf("interrupted restore proceeded without its datastore: %v", err)
	}
	if err := EnsureVMStorageMoveIdle(definitions, id); !errors.Is(err, ErrVMBackupReplacementInProgress) {
		t.Fatalf("the VM could start during the interrupted replacement: %v", err)
	}
	run("mount", "-o", "loop", image, mount)
	mounted = true
	run(imageTool, "compare", "-f", "raw", "-F", "qcow2", oldRaw[2], filepath.Join(oldDirectory, current.DataDisks[2].fileName()))
	if err := os.Rename(repo, repo+"-offline"); err != nil {
		t.Fatal(err)
	}
	got, err := finishBackupReplacement(ctx, id, definitions, guest, stage, saved, stopped)
	if err != nil || got.Revision() != replacement.Revision() {
		t.Fatalf("resume without the backup repository: %v, %+v", err, got)
	}
	if _, err := os.Stat(oldDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old mounted generation was retained after completion: %v", err)
	}
	if got.DataDisks[2] != (VMDataDisk{}) || got.DataDisks[4].StorageID != "" {
		t.Fatalf("incorrect final data placement: %+v", got.DataDisks)
	}
	run(imageTool, "compare", "-f", "raw", "-F", "qcow2", raw[0], filepath.Join(newDirectory, got.DataDisks[0].fileName()))
	run(imageTool, "compare", "-f", "raw", "-F", "qcow2", raw[4], filepath.Join(guest, got.DataDisks[4].fileName()))
	if err := EnsureVMStorageMoveIdle(definitions, id); err != nil {
		t.Fatal(err)
	}
	replay, err := completedBackupReplacement(ctx, definitions, filepath.Dir(guest), id, current.Revision(), request)
	if err != nil || replay.Revision() != got.Revision() {
		t.Fatalf("replayed receipt changed the disk generation: %v", err)
	}
	t.Log("BBHYPER_MOUNTED_REPLACEMENT_RECOVERED_AFTER_DEFINITION_OK")
}
