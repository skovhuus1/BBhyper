package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeBackupRetentionJournal(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RETENTION_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with the retention unit")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if !VMBackupRetentionReady() {
		t.Fatal("the installed appliance did not provision the retention service")
	}
	work, err := os.MkdirTemp("/var/lib/bbhyper", "retention-test-")
	must(err)
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	repo := backup.ManagedRepository{ID: NewID(), Name: "Retention fixture", Path: work}
	must(backup.Initialize(repo.Path))
	must(backup.RegisterManagedRepository(repo))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repo.ID+".json")) })
	repository, err := backup.OpenRegisteredRepository(repo.ID)
	must(err)
	defer repository.Close()
	vmID := NewID()
	now := time.Now().UTC()
	old := seedRetentionFixture(t, repository, vmID, now.Add(-3*time.Hour), 'a')
	kept := seedRetentionFixture(t, repository, vmID, now.Add(-2*time.Hour), 'b')
	held := seedRetentionFixture(t, repository, vmID, now.Add(-time.Hour), 'c')

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	await := func(id string, input backup.RetentionRequest) backup.RetentionStatus {
		t.Helper()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchBackupRetention(ctx, id, input)
			if err != nil || !status.Valid(input) {
				t.Fatalf("unexpected retention dispatch result: %+v, %v", status, err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no host result for %s: %v", input.Operation, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	protect := backup.RetentionRequest{RepositoryID: repo.ID, Operation: backup.RetentionProtect, Change: &backup.RetentionProtectionChange{
		PointID: held.Manifest.ID, ManifestSHA256: held.SHA256, Protection: backup.RetentionProtection{ManualHold: true},
	}}
	if result := await(NewID(), protect); result.State != "completed" || result.Receipt.Protection == nil || !result.Receipt.Protection.ManualHold {
		t.Fatalf("the node did not confirm the manual hold: %+v", result)
	}
	preview, err := backup.PreviewManagedRetention(ctx, backup.RetentionPreviewQuery{RepositoryID: repo.ID, AsOf: now, Policy: backup.RetentionPolicy{VMID: vmID, KeepLast: 1}})
	must(err)
	if preview.ExpireCount != 1 || len(preview.Points) != 3 || !preview.Points[0].ManualHold {
		t.Fatalf("unexpected managed preview: %+v", preview)
	}
	apply := backup.RetentionRequest{RepositoryID: repo.ID, Operation: backup.RetentionApply, Run: &backup.RetentionRun{
		PlanID: preview.PlanID, AsOf: preview.AsOf, Policy: backup.RetentionPolicy{VMID: vmID, KeepLast: 1},
	}}
	job := NewID()
	finished := await(job, apply)
	if finished.State != "completed" || finished.Receipt.ExpiredCount != 1 {
		t.Fatalf("the node did not confirm expiration: %+v", finished)
	}
	if _, err := repository.OpenPoint(old.Manifest.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired backup stayed accessible: %v", err)
	}
	// Lose the host's outer result after the repository has committed the operation.
	must(os.Remove(filepath.Join(backupRetentionJobs, job, "result.json")))
	if replay := await(job, apply); !reflect.DeepEqual(finished, replay) {
		t.Fatalf("the node returned another result for the same job: %+v", replay)
	}
	collect := backup.RetentionRequest{RepositoryID: repo.ID, Operation: backup.RetentionCollect}
	if result := await(NewID(), collect); result.State != "completed" || result.Receipt.Collection.RemovedChunks != 1 {
		t.Fatalf("the node collected the wrong objects: %+v", result)
	}
	for _, id := range []string{kept.Manifest.ID, held.Manifest.ID} {
		point, err := repository.OpenPoint(id)
		must(err)
		err = point.Verify(ctx)
		point.Close()
		must(err)
	}
}

func seedRetentionFixture(t *testing.T, repository *backup.Repository, vmID string, createdAt time.Time, value byte) backup.RecoveryPoint {
	t.Helper()
	id := NewID()
	stage, err := repository.Begin(id)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	index, err := stage.WriteChunkedDisk(t.Context(), vmID, 512, bytes.NewReader(bytes.Repeat([]byte{value}, 512)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(backup.Manifest{Version: backup.ChunkedVersion, ID: id, VMID: vmID,
		CreatedAt: createdAt, Definition: json.RawMessage(`{"name":"retention-fixture"}`), VirtualBytes: 512, Files: []backup.File{index},
		ChunkedDisk: &backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stage.ChunkedDiskStoredBytes()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	return point
}
