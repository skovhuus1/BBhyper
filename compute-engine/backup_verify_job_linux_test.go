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

func TestNativeBackupVerificationJournal(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VERIFY_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the verification unit")
	}
	work, err := os.MkdirTemp("/var/lib/bbhyper", "verify-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	raw := filepath.Join(work, "source.raw")
	if err := os.WriteFile(raw, []byte("verification test disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
	point := recoveryTestPoint(t, work, raw)
	repo := backup.ManagedRepository{ID: NewID(), Name: "Verification fixture", Path: filepath.Join(work, "repository")}
	if err := backup.RegisterManagedRepository(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repo.ID+".json")) })

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	input := backup.VerificationRequest{RepositoryID: repo.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	await := func(id string, input backup.VerificationRequest) backup.VerificationStatus {
		t.Helper()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchBackupVerification(ctx, id, input)
			if err != nil || !status.Valid(input) {
				t.Fatalf("dispatch verification: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no host verification result for %s: %v", id, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	id := NewID()
	first, err := DispatchBackupVerification(ctx, id, input)
	if err != nil || first.State != "pending" {
		t.Fatalf("initial verification dispatch: %+v, %v", first, err)
	}
	finished := await(id, input)
	if finished.State != "completed" || finished.Receipt == nil || finished.Receipt.Files != 1 {
		t.Fatalf("verification did not issue a receipt: %+v", finished)
	}
	badInput := input
	badInput.ManifestSHA256 = strings.Repeat("0", 64)
	if _, err := DispatchBackupVerification(ctx, id, badInput); !errors.Is(err, ErrBackupVerifyConflict) {
		t.Fatalf("a reused job identifier accepted another manifest: %v", err)
	}
	if status := await(NewID(), badInput); status.State != "failed" || status.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("a different digest was accepted: %+v", status)
	}

	file, err := os.OpenFile(filepath.Join(repo.Path, input.PointID, backup.DiskName), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte{0}, 0)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if status := await(NewID(), input); status.State != "failed" || status.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("a modified disk was accepted: %+v", status)
	}
	if repeated := await(id, input); repeated.State != "completed" || repeated.Receipt == nil ||
		!repeated.Receipt.VerifiedAt.Equal(finished.Receipt.VerifiedAt) {
		t.Fatalf("a recorded verification receipt was replaced: %+v", repeated)
	}
}
