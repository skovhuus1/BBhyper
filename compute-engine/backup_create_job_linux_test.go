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
)

func TestNativeBackupCreationJournal(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CREATE_BACKUP_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the backup creation unit")
	}
	work, err := os.MkdirTemp("/var/lib/bbhyper", "backup-create-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	raw := filepath.Join(work, "source.raw")
	if err := os.WriteFile(raw, []byte("creation fixture disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
	guest := Definition{Version: Version, ID: NewID(), Name: "Backup creation fixture", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	guest, err = importLocalVM(ctx, guest, raw, "raw", DefinitionsDir, "/var/lib", "")
	if err != nil {
		t.Fatal(err)
	}
	repo := backup.ManagedRepository{ID: NewID(), Name: "Creation fixture", Path: filepath.Join(work, "repository")}
	if err := os.Mkdir(repo.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := backup.Initialize(repo.Path); err != nil {
		t.Fatal(err)
	}
	if err := backup.RegisterManagedRepository(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repo.ID+".json")) })
	repository, err := backup.OpenRegisteredRepository(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	input := backup.CreationRequest{RepositoryID: repo.ID, VMID: guest.ID, Revision: guest.Revision()}
	await := func(id string, input backup.CreationRequest) backup.CreationStatus {
		t.Helper()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchBackupCreation(ctx, id, input)
			if err != nil || !status.Valid(id, input) {
				t.Fatalf("dispatch backup creation: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no host backup result for %s: %v", id, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	stale := input
	stale.Revision = strings.Repeat("0", 64)
	if status := await(NewID(), stale); status.State != "failed" || status.ErrorCode != "vm_revision_changed" {
		t.Fatalf("a stale VM revision was accepted: %+v", status)
	}
	if points, err := repository.List(); err != nil || len(points) != 0 {
		t.Fatalf("a rejected backup published a point: %+v, %v", points, err)
	}

	id := NewID()
	status := await(id, input)
	if status.State != "completed" || status.Receipt == nil {
		t.Fatalf("backup creation did not issue a receipt: %+v", status)
	}
	point := backupRestorePoint(t, repository, id)
	if err := point.Verify(ctx); err != nil || point.SHA256 != status.Receipt.ManifestSHA256 {
		t.Fatalf("the stored point did not match the backup receipt: %v", err)
	}
	path := filepath.Join(repo.Path, id, backup.DiskName)
	if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, path).CombinedOutput(); err != nil {
		t.Fatalf("compare backup with source: %v: %s", err, output)
	}
	if _, err := DispatchBackupCreation(ctx, id, stale); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("a different revision reused a backup job id: %v", err)
	}
	if err := os.Remove(filepath.Join(backupCreateJobs, id, "result.json")); err != nil {
		t.Fatal(err)
	}
	if repeated := await(id, input); repeated.Receipt == nil || *repeated.Receipt != *status.Receipt {
		t.Fatalf("a retry after publication did not recover the same receipt: %+v", repeated)
	}
	if points, err := repository.List(); err != nil || len(points) != 1 {
		t.Fatalf("a retry created another recovery point: %+v, %v", points, err)
	}
}
