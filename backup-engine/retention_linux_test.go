package backup

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRepositoryRetentionProtection(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	repository, _ := newChunkTestRepository(t)
	data := bytes.NewReader(make([]byte, 512))
	first := publishChunkTestPoint(t, repository, chunkTestFull, data, 512, nil, nil)
	second := publishChunkTestPoint(t, repository, chunkTestDelta, data, 512, nil, nil)
	policy, now := RetentionPolicy{KeepLast: 1}, time.Now().UTC()
	plan, err := repository.PlanRetention(t.Context(), policy, now)
	if err != nil || len(plan.Points) != 2 || !plan.Points[0].Keep || plan.Points[1].Keep {
		t.Fatalf("the initial plan did not select the latest point: %+v, %v", plan, err)
	}
	protected := RetentionProtection{ManualHold: true, Protected: true}
	if err := repository.SetRetentionProtection(t.Context(), first.Manifest.ID, strings.Repeat("0", 64), protected); !errors.Is(err, ErrRetentionChanged) {
		t.Fatalf("setting protection with the wrong digest returned %v", err)
	}
	if err := repository.SetRetentionProtection(t.Context(), first.Manifest.ID, first.SHA256, protected); err != nil {
		t.Fatal(err)
	}
	selected, err := repository.PlanRetention(t.Context(), policy, now)
	if err != nil || selected.ID == plan.ID || len(selected.Points) != 2 {
		t.Fatalf("a protection change did not invalidate the preview: %+v, %v", selected, err)
	}
	for _, point := range selected.Points {
		if !point.Keep || (point.ID == first.Manifest.ID && point.RetentionProtection != protected) ||
			(point.ID == second.Manifest.ID && point.RetentionProtection != (RetentionProtection{})) {
			t.Fatalf("unexpected protected plan: %+v", point)
		}
	}
	point, err := repository.OpenPoint(first.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.lockReaders(unix.LOCK_EX); !errors.Is(err, ErrBusy) {
		t.Fatalf("an active reader did not protect its recovery point: %v", err)
	}
	point.Close()
	exclusive, err := repository.lockReaders(unix.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.OpenPoint(second.Manifest.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("an active maintenance lease did not block a new reader: %v", err)
	}
	exclusive.Close()
	if err := repository.root.WriteFile(filepath.Join(first.Manifest.ID, retentionProtectionFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.PlanRetention(t.Context(), policy, now); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("unreadable protection was treated as eligible: %v", err)
	}
}

func TestCollectUnreferencedChunks(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	repository, path := newChunkTestRepository(t)
	ctx := t.Context()
	disk := make([]byte, DiskChunkBytes+512)
	disk[0], disk[len(disk)-1] = 'a', 'b'
	first := publishChunkTestPoint(t, repository, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	opened, err := repository.OpenPoint(first.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	delta := bytes.Clone(disk)
	delta[len(delta)-1] = 'y'
	second := publishChunkTestPoint(t, repository, chunkTestDelta, bytes.NewReader(delta), uint64(len(delta)), opened,
		[]DiskRange{{Offset: DiskChunkBytes, Length: 512}})
	stage, err := repository.Begin(chunkTestFailed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.WriteChunkedDisk(ctx, chunkTestVM, 512, bytes.NewReader(bytes.Repeat([]byte{9}, 512)), nil, nil); err != nil {
		stage.Close()
		t.Fatal(err)
	}
	if _, err := repository.CollectUnreferencedChunks(ctx); !errors.Is(err, ErrBusy) {
		stage.Close()
		t.Fatalf("collection overlapped an active writer: %v", err)
	}
	stage.Close()
	count, bytesBefore := testChunkStorage(t, path)
	if count != 4 {
		t.Fatalf("expected three shared live objects and one orphan, got %d", count)
	}

	index, _, err := opened.openDiskIndex(ctx, DiskIndexName, opened.Manifest.VirtualBytes)
	if err != nil {
		t.Fatal(err)
	}
	var referenced chunkID
	if _, err := index.ReadAt(referenced[:], 0); err != nil {
		index.Close()
		t.Fatal(err)
	}
	index.Close()
	name := hex.EncodeToString(referenced[:])
	original := filepath.Join(path, chunkDirectory, name[:2], name)
	parked := filepath.Join(path, "fixture-chunk")
	if err := os.Rename(original, parked); err != nil {
		t.Fatal(err)
	}
	if result, err := repository.CollectUnreferencedChunks(ctx); !errors.Is(err, ErrIntegrity) || result.RemovedChunks != 0 {
		t.Fatalf("missing references did not prevent all collection: %+v, %v", result, err)
	}
	if err := os.Rename(parked, original); err != nil {
		t.Fatal(err)
	}
	if after, _ := testChunkStorage(t, path); after != count {
		t.Fatal("preflight removed data after an integrity error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if result, err := repository.CollectUnreferencedChunks(canceled); !errors.Is(err, context.Canceled) || result.RemovedChunks != 0 {
		t.Fatalf("canceled collection changed stored data: %+v, %v", result, err)
	}
	result, err := repository.CollectUnreferencedChunks(ctx)
	if err != nil || result.RemovedChunks != 1 {
		t.Fatalf("expected only the orphan to be collected: %+v, %v", result, err)
	}
	remaining, bytesAfter := testChunkStorage(t, path)
	if remaining != 3 || result.RemovedStoredBytes != uint64(bytesBefore-bytesAfter) {
		t.Fatalf("unexpected chunk accounting: %+v, %d remain", result, remaining)
	}
	if err := opened.Verify(ctx); err != nil {
		t.Fatalf("the open recovery point lost shared blocks: %v", err)
	}
	kept, err := repository.OpenPoint(second.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	if err := kept.Verify(ctx); err != nil {
		t.Fatalf("the retained incremental recovery point lost shared blocks: %v", err)
	}
	if repeated, err := repository.CollectUnreferencedChunks(ctx); err != nil || repeated.RemovedChunks != 0 {
		t.Fatalf("collection was not safe to repeat: %+v, %v", repeated, err)
	}
}

func TestApplyRetentionKeepsSharedChunks(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	repository, path := newChunkTestRepository(t)
	ctx := t.Context()
	disk := make([]byte, DiskChunkBytes+512)
	disk[0], disk[len(disk)-1] = 'a', 'b'
	first := publishChunkTestPoint(t, repository, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	reader, err := repository.OpenPoint(first.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	changed := bytes.Clone(disk)
	changed[len(changed)-1] = 'c'
	second := publishChunkTestPoint(t, repository, chunkTestDelta, bytes.NewReader(changed), uint64(len(changed)), reader,
		[]DiskRange{{Offset: DiskChunkBytes, Length: 512}})
	policy, now := RetentionPolicy{KeepLast: 1}, time.Now().UTC()
	plan, err := repository.PlanRetention(ctx, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ApplyRetention(ctx, policy, now, plan.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("retention did not wait for an open recovery point: %v", err)
	}
	reader.Close()
	if err := repository.SetRetentionProtection(ctx, first.Manifest.ID, first.SHA256, RetentionProtection{ManualHold: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.ApplyRetention(ctx, policy, now, plan.ID); !errors.Is(err, ErrRetentionChanged) {
		t.Fatalf("an old preview bypassed a new hold: %v", err)
	}
	if err := repository.SetRetentionProtection(ctx, first.Manifest.ID, first.SHA256, RetentionProtection{}); err != nil {
		t.Fatal(err)
	}
	result, err := repository.ApplyRetention(ctx, policy, now, plan.ID)
	if err != nil || !reflect.DeepEqual(result.ExpiredPointIDs, []string{first.Manifest.ID}) || len(result.KeptPointIDs) != 0 {
		t.Fatalf("unexpected retention result: %+v, %v", result, err)
	}
	if _, err := repository.OpenPoint(first.Manifest.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the expired backup stayed visible: %v", err)
	}
	if count, _ := testChunkStorage(t, path); count != 3 {
		t.Fatalf("expiration removed chunks before inspecting live references: %d remain", count)
	}
	if collected, err := repository.CollectUnreferencedChunks(ctx); err != nil || collected.RemovedChunks != 1 {
		t.Fatalf("did not reclaim exactly the unreferenced block: %+v, %v", collected, err)
	}
	point, err := repository.OpenPoint(second.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer point.Close()
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("the incremental backup lost its shared block: %v", err)
	}
	if repeated, err := repository.ApplyRetention(ctx, policy, now, plan.ID); err != nil || !reflect.DeepEqual(repeated, result) {
		t.Fatalf("retention did not return its original result: %+v, %v", repeated, err)
	}
}

func TestResumeRetentionAfterRename(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	repository, path := newChunkTestRepository(t)
	ctx := t.Context()
	data := bytes.NewReader(make([]byte, 512))
	first := publishChunkTestPoint(t, repository, chunkTestFull, data, 512, nil, nil)
	second := publishChunkTestPoint(t, repository, chunkTestDelta, data, 512, nil, nil)
	latest := publishChunkTestPoint(t, repository, chunkTestFailed, data, 512, nil, nil)
	policy, now := RetentionPolicy{KeepLast: 1}, time.Now().UTC()
	plan, err := repository.PlanRetention(ctx, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	approval := retentionApproval{PlanID: plan.ID, Repository: plan.Repository, AsOf: plan.AsOf, Policy: policy}
	if _, err := repository.prepareRetention(ctx, approval, plan.Points); err != nil {
		t.Fatal(err)
	}
	if err := repository.root.Rename(first.Manifest.ID, retiredPointPrefix+first.Manifest.ID); err != nil {
		t.Fatal(err)
	}
	if err := repository.dir.Sync(); err != nil {
		t.Fatal(err)
	}
	repository.Close()
	repository, err = OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if _, err := repository.Begin(first.Manifest.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("a new backup reused the ID of an unfinished expiration: %v", err)
	}
	if _, err := repository.CollectUnreferencedChunks(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("collection overlapped an unfinished expiration: %v", err)
	}
	if err := repository.SetRetentionProtection(ctx, second.Manifest.ID, second.SHA256, RetentionProtection{Protected: true}); err != nil {
		t.Fatal(err)
	}
	result, err := repository.ApplyRetention(ctx, policy, now, plan.ID)
	if err != nil || !reflect.DeepEqual(result.ExpiredPointIDs, []string{first.Manifest.ID}) ||
		!reflect.DeepEqual(result.KeptPointIDs, []string{second.Manifest.ID}) {
		t.Fatalf("resumption lost either the receipt or the new protection: %+v, %v", result, err)
	}
	points, err := repository.List()
	if err != nil || len(points) != 2 || points[0].Manifest.ID != latest.Manifest.ID || points[1].Manifest.ID != second.Manifest.ID {
		t.Fatalf("unexpected catalog after resumption: %+v, %v", points, err)
	}
	for _, path := range []string{retentionJournalName, retiredPointPrefix + first.Manifest.ID} {
		if _, err := repository.root.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("completed expiration retained %s: %v", path, err)
		}
	}
}

func TestResumeRetentionAfterReceipt(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	repository, path := newChunkTestRepository(t)
	ctx := t.Context()
	data := bytes.NewReader(make([]byte, 512))
	first := publishChunkTestPoint(t, repository, chunkTestFull, data, 512, nil, nil)
	publishChunkTestPoint(t, repository, chunkTestDelta, data, 512, nil, nil)
	policy, now := RetentionPolicy{KeepLast: 1}, time.Now().UTC()
	plan, err := repository.PlanRetention(ctx, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	approval := retentionApproval{PlanID: plan.ID, Repository: plan.Repository, AsOf: plan.AsOf, Policy: policy}
	if _, err := repository.prepareRetention(ctx, approval, plan.Points); err != nil {
		t.Fatal(err)
	}
	retired := retiredPointPrefix + first.Manifest.ID
	if err := repository.root.Rename(first.Manifest.ID, retired); err != nil {
		t.Fatal(err)
	}
	if err := repository.dir.Sync(); err != nil {
		t.Fatal(err)
	}
	receipt := retentionReceipt{Approval: approval, Result: RetentionResult{
		PlanID: plan.ID, ExpiredPointIDs: []string{first.Manifest.ID}, KeptPointIDs: []string{},
	}}
	if err := repository.publishRetentionRecord(retentionReceiptPrefix+plan.ID, receipt); err != nil {
		t.Fatal(err)
	}
	if err := repository.root.RemoveAll(retired); err != nil {
		t.Fatal(err)
	}
	repository.Close()
	repository, err = OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	result, err := repository.ApplyRetention(ctx, policy, now, plan.ID)
	if err != nil || !reflect.DeepEqual(result, receipt.Result) {
		t.Fatalf("resuming completed expiration changed its receipt: %+v, %v", result, err)
	}
	if _, err := repository.root.Lstat(retentionJournalName); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resuming cleanup did not remove the journal: %v", err)
	}
	if result, err := repository.CollectUnreferencedChunks(ctx); err != nil || result.RemovedChunks != 0 {
		t.Fatalf("resumed cleanup did not preserve the shared block: %+v, %v", result, err)
	}
}
