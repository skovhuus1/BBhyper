package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeBackupCheckJournal(t *testing.T) {
	guest := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if os.Getenv("BBHYPER_TEST_CHECK_BACKUP_DISPOSABLE") != "1" || guest == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the recovery check unit and fixture disk")
	}
	if !VMBackupCheckReady() {
		t.Fatal("the test host does not advertise KVM readiness for backup checks")
	}
	work := t.TempDir()
	point := recoveryTestPoint(t, work, guest)
	repository := backup.ManagedRepository{ID: NewID(), Name: "Recovery check fixture", Path: filepath.Join(work, "repository")}
	if err := backup.RegisterManagedRepository(repository); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repository.ID+".json")) })
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Minute)
	defer cancel()
	input := backup.RestoreCheckRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: repository.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256,
	}, RestoreCheckSettings: backup.RestoreCheckSettings{TimeoutSeconds: 240, Application: "/bin/busybox", Arguments: []string{"true"}}}
	await := func(id string, input backup.RestoreCheckRequest) backup.RestoreCheckStatus {
		t.Helper()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchBackupCheck(ctx, id, input)
			if err != nil || !status.Valid(id, input) {
				t.Fatalf("dispatch recovery check: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no host check result for %s: %v", id, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	bad := input
	bad.ManifestSHA256 = strings.Repeat("0", 64)
	if status := await(NewID(), bad); status.Report != nil || status.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("unexpected result for a stale manifest: %+v", status)
	}
	id := NewID()
	pass := await(id, input)
	if pass.State != "completed" || pass.Report.TestVMID == point.Manifest.VMID {
		t.Fatalf("the isolated boot check did not succeed: %s (%+v)", pass.ErrorCode, pass.Report)
	}
	if err := os.Remove(filepath.Join(backupCheckJobs, id, "result.json")); err != nil {
		t.Fatal(err)
	}
	if replay := await(id, input); replay.Report == nil || *replay.Report != *pass.Report {
		t.Fatalf("the node did not reuse its published report: %+v", replay)
	}
	failed := input
	failed.Arguments = []string{"false"}
	if _, err := DispatchBackupCheck(ctx, id, failed); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("a changed application command reused the same job id: %v", err)
	}
	result := await(NewID(), failed)
	if result.State != "failed" || result.Report == nil || !result.Report.RestoreTested ||
		!result.Report.CleanupCompleted || result.ErrorCode != "backup_check_application_failed" {
		t.Fatalf("the application failure hid the successful boot check: %+v", result)
	}
	if _, err := Load(DefinitionsDir, pass.Report.TestVMID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary test VM appeared in the production inventory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restoreCheckWork, "run-"+id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary workspace still exists: %v", err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("the restore check changed the backup: %v", err)
	}
}
