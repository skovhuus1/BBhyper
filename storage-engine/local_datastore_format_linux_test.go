package storage

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDatastoreOneFormatAcrossRetries(t *testing.T) {
	dir := t.TempDir()
	const id = "c5aaa222-bc23-4a64-96fa-f1f9fb44c916"
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := claimLocalFormat(dir, id); err == nil {
				winners.Add(1)
			} else if !errors.Is(err, ErrLocalDatastoreFormatReview) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 || !errors.Is(claimLocalFormat(dir, id), ErrLocalDatastoreFormatReview) {
		t.Fatal("format replay")
	}
}

func TestDatastoreLinkReconciliation(t *testing.T) {
	for _, test := range []struct {
		name  string
		ready int
		fail  bool
		want  error
		calls int
	}{
		{"already ready", 1, false, nil, 0}, {"late despite trigger failure", 3, false, nil, 1}, {"wrong disk", 0, true, ErrLocalDatastoreDiskChanged, 0}, {"missing", 0, false, ErrLocalDatastoreLink, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			checks, calls := 0, 0
			err := awaitLocalDatastoreLink(ctx, func() (bool, error) {
				checks++
				if test.fail {
					return false, ErrLocalDatastoreDiskChanged
				}
				return checks == test.ready, nil
			}, func(context.Context) error { calls++; return errors.New("exit status 1") })
			if !errors.Is(err, test.want) || calls != test.calls {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestReformatConfirmation(t *testing.T) {
	const uuid = "c5aaa222-bc23-4a64-96fa-f1f9fb44c916"
	c := LocalDatastoreChange{Name: "Test", Disk: ZFSPoolDiskRef{ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)}, Format: "xfs", ReplaceID: uuid, ReplaceType: "ext4"}
	if !c.Valid() || c.Confirmation() != "SLET "+uuid+" Test xfs" {
		t.Fatal(c)
	}
	for _, change := range []func(*LocalDatastoreChange){
		func(v *LocalDatastoreChange) { v.ImportID = uuid }, func(v *LocalDatastoreChange) { v.DetachID = uuid }, func(v *LocalDatastoreChange) { v.Format = "" }, func(v *LocalDatastoreChange) { v.Format = "unknown" }, func(v *LocalDatastoreChange) { v.ReplaceType = "" }, func(v *LocalDatastoreChange) { v.ReplaceID = "" }} {
		bad := c
		change(&bad)
		if bad.Valid() {
			t.Fatal("unsafe combination", bad)
		}
	}
}
