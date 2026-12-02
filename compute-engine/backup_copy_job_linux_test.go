package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeBackupCopyJournal(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_COPY_BACKUP_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the copy unit")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work, err := os.MkdirTemp("/var/lib/bbhyper", "backup-copy-test-")
	must(err)
	defer os.RemoveAll(work)
	raw := filepath.Join(work, "guest.raw")
	buildGuestBoot(t, raw)
	must(os.Truncate(raw, 12<<20))
	point := recoveryTestPoint(t, work, raw)
	source := backup.ManagedRepository{ID: NewID(), Name: "Source fixture", Path: filepath.Join(work, "repository")}
	target := backup.ManagedRepository{ID: NewID(), Name: "Copy fixture", Path: filepath.Join(work, "copy")}
	must(os.Mkdir(target.Path, 0700))
	must(backup.Initialize(target.Path))
	for _, repository := range []backup.ManagedRepository{source, target} {
		must(backup.RegisterManagedRepository(repository))
		t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repository.ID+".json")) })
	}
	input := backup.CopyRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: source.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256,
	}, DestinationRepositoryID: target.ID}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	id := NewID()
	await := func() backup.CopyStatus {
		t.Helper()
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		for {
			status, err := DispatchBackupCopy(ctx, id, input)
			if err != nil || !status.Valid(input) {
				t.Fatalf("dispatch copy: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-tick.C:
			}
		}
	}
	if status := await(); status.State != "completed" || status.Receipt.Reused {
		t.Fatalf("native copy is missing: %+v", status)
	}
	must(os.Remove(filepath.Join(backupCopyJobs, id, "result.json")))
	if replay := await(); replay.State != "completed" || !replay.Receipt.Reused {
		t.Fatalf("native copy journal did not recover its result: %+v", replay)
	}
	changed := input
	changed.DestinationRepositoryID = NewID()
	if _, err := DispatchBackupCopy(ctx, id, changed); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("the same job accepted a different destination: %v", err)
	}
	if binary := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE"); binary != "" {
		out, err := exec.CommandContext(ctx, binary, "backup", "copy", "--source-id", source.ID, "--destination-id", target.ID,
			"--id", point.Manifest.ID, "--expect-manifest", point.SHA256).CombinedOutput()
		var result backup.CopyReceipt
		if err != nil || json.Unmarshal(out, &result) != nil || !result.Reused {
			t.Fatalf("CLI copy: %v: %s", err, out)
		}
	}
	repository, err := backup.OpenRegisteredRepository(target.ID)
	must(err)
	defer repository.Close()
	copied, err := repository.OpenPoint(point.Manifest.ID)
	must(err)
	defer copied.Close()
	must(copied.Verify(ctx))
	if copied.SHA256 != point.SHA256 {
		t.Fatal("the backup copy changed the manifest digest")
	}
}
