package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"virtualization-platform/storage-engine"
)

func TestScrubReceiptObservesTheSameScanAfterLostReply(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	dir := t.TempDir()
	state := storage.ZFSScrubStatus{PoolGUID: "19", Pool: "testpool", State: "idle", CanStart: true}
	observe := func(context.Context, string) (storage.ZFSScrubStatus, error) { return state, nil }
	starts := 0
	start := func(context.Context, string) error {
		starts++
		started := time.Now().UTC().Truncate(time.Second)
		state.State, state.StartedAt, state.CanStart = "running", &started, false
		return storage.ErrZFSScrubUnknown
	}
	run := func(guid string) (ZFSScrubRun, error) {
		return scrubWithReceipt(t.Context(), dir, id, guid, observe, start)
	}
	var failure VMError
	if _, err := run("19"); !errors.As(err, &failure) || failure.Code != "zfs_scrub_unconfirmed" {
		t.Fatalf("lost response was not reported: %v", err)
	}
	running, err := run("19")
	if err != nil || running.Status == nil || running.Status.State != "running" {
		t.Fatalf("polling did not recover the scan: %+v, %v", running, err)
	}
	if _, err := run("21"); !errors.As(err, &failure) || failure.Code != "zfs_scrub_conflict" {
		t.Fatalf("same request ID was accepted for another pool: %v", err)
	}
	newer := state.StartedAt.Add(time.Second)
	state.StartedAt = &newer
	if _, err := run("19"); !errors.As(err, &failure) || failure.Code != "zfs_scrub_unconfirmed" {
		t.Fatalf("a different scan was reported as the original: %v", err)
	}
	finished := running.Status.StartedAt.Add(time.Minute)
	count := uint64(0)
	state.StartedAt, state.FinishedAt, state.ScanErrors = running.Status.StartedAt, &finished, &count
	state.State, state.RepairSize = "completed", "4K"
	completed, err := run("19")
	if err != nil || completed.Status == nil || completed.Status.RepairSize != "4K" {
		t.Fatalf("completion did not survive reconciliation: %+v, %v", completed, err)
	}
	state = storage.ZFSScrubStatus{}
	replay, err := run("19")
	if err != nil || replay.Status == nil || !replay.Status.FinishedAt.Equal(finished) || starts != 1 {
		t.Fatalf("a finished job was repeated or lost: %+v, %v, starts=%d", replay, err, starts)
	}
}
