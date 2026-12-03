package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/storage-engine"
)

func TestZFSPoolCreationReusesItsRecordAfterLostReply(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	dir := t.TempDir()
	plan := storage.ZFSPoolCreatePlan{Name: "tank", Layout: "single", Disks: []storage.ZFSPoolDiskRef{
		{ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)},
	}}
	var calls int
	apply := func(_ context.Context, job string, input storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
		calls++
		if job != id || input.Revision() != plan.Revision() {
			t.Fatal("a different creation plan reached the host")
		}
		if calls == 1 {
			return storage.ZFSPoolCreated{}, storage.ErrZFSPoolCreateUnconfirmed
		}
		return storage.ZFSPoolCreated{Pool: plan.Name, PoolGUID: "19", Layout: plan.Layout, MemberCount: 1}, nil
	}
	run := func(input storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
		return createZFSPoolWithRecord(t.Context(), dir, id, input, apply)
	}
	var failure VMError
	if _, err := run(plan); !errors.As(err, &failure) || failure.Code != "zfs_pool_create_unconfirmed" {
		t.Fatalf("the interrupted operation was not held for recovery: %v", err)
	}
	altered := plan
	altered.Name = "other"
	if _, err := run(altered); !errors.As(err, &failure) || failure.Code != "zfs_pool_create_conflict" {
		t.Fatalf("an uncertain operation accepted a changed plan: %v", err)
	}
	result, err := run(plan)
	if err != nil || !result.Matches(plan) {
		t.Fatalf("the operation could not be recovered: %+v, %v", result, err)
	}
	replayed, err := run(plan)
	if err != nil || replayed != result || calls != 2 {
		t.Fatalf("a completed operation wrote more than once: %+v, %v, calls=%d", replayed, err, calls)
	}
}
