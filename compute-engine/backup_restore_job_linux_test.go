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

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

func TestNativeBackupRestoreJournal(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RESTORE_BACKUP_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the restore unit")
	}
	work, err := os.MkdirTemp("/var/lib/bbhyper", "backup-restore-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	raw := filepath.Join(work, "source.raw")
	buildGuestBoot(t, raw)
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
	point := recoveryTestPoint(t, work, raw)
	repo := backup.ManagedRepository{ID: NewID(), Name: "Restore fixture", Path: filepath.Join(work, "repository")}
	if err := backup.RegisterManagedRepository(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repo.ID+".json")) })

	input := backup.RestoreRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: repo.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256,
	}, Name: "Restored fixture"}
	await := func(id string, input backup.RestoreRequest) backup.RestoreStatus {
		t.Helper()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchBackupRestore(ctx, id, input)
			if err != nil || !status.Valid(id, input) {
				t.Fatalf("dispatch backup restore: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no host restore result for %s: %v", id, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	assertRejected := func(id, code string, input backup.RestoreRequest) {
		t.Helper()
		if status := await(id, input); status.State != "failed" || status.ErrorCode != code {
			t.Fatalf("unexpected restore result: %+v", status)
		}
		if _, err := Load(DefinitionsDir, id); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a rejected restore published a VM: %v", err)
		}
	}
	stale := input
	stale.ManifestSHA256 = strings.Repeat("0", 64)
	assertRejected(NewID(), "backup_catalog_integrity", stale)
	assertRejected(point.Manifest.VMID, "backup_restore_conflict", input)
	staleNetwork := input
	staleNetwork.NetworkVLAN, staleNetwork.NetworkGeneration = 1, strings.Repeat("1", 64)
	assertRejected(NewID(), "port_group_plan_changed", staleNetwork)

	id := NewID()
	status := await(id, input)
	if status.State != "completed" || status.Receipt == nil {
		t.Fatalf("backup restore did not issue a receipt: %+v", status)
	}
	vm, err := Load(DefinitionsDir, id)
	if err != nil || vm.NetworkVLAN != 0 || vm.Name != input.Name || vm.SystemDiskBytes() != point.Manifest.VirtualBytes {
		t.Fatalf("the restored VM was not registered with its selected configuration: %+v, %v", vm, err)
	}
	state := filepath.Join("/var/lib/private", "bbhyper-guest-"+id)
	path := filepath.Join(state, backup.DiskName)
	if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, path).CombinedOutput(); err != nil {
		t.Fatalf("compare backup with restored disk: %v: %s", err, output)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(backupRestoreJobs, id, "result.json")); err != nil {
		t.Fatal(err)
	}
	if repeated := await(id, input); repeated.State != "completed" || repeated.Receipt == nil || repeated.Receipt.VMID != vm.ID {
		t.Fatalf("same job did not recover its restored VM: %+v", repeated)
	}
	if replayed, err := os.Stat(path); err != nil || !os.SameFile(info, replayed) {
		t.Fatalf("restore replay replaced the disk: %v", err)
	}
	socket, stop := startBackupTestVM(t, ctx, vm, state, work)
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	stop()

	attached := input
	attached.NetworkVLAN, attached.NetworkGeneration = 1, network.GroupRevision("builtin:1")
	withNetworkID := NewID()
	if result := await(withNetworkID, attached); result.State != "completed" {
		t.Fatalf("restore to a selected network: %+v", result)
	}
	withNetwork, err := Load(DefinitionsDir, withNetworkID)
	if err != nil || withNetwork.NetworkVLAN != attached.NetworkVLAN || withNetwork.NetworkGeneration != attached.NetworkGeneration {
		t.Fatalf("restore did not preserve the selected destination network: %+v, %v", withNetwork, err)
	}
}
