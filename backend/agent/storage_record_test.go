package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/storage-engine"
)

func TestLocalDatastoreRecordIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.json")
	change := storage.LocalDatastoreChange{Name: "Test", Disk: storage.ZFSPoolDiskRef{
		ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64),
	}}
	for range 2 {
		if got, err := loadLocalDatastoreRecord(path, change); err != nil || got.Change != change {
			t.Fatalf("create or replay: %+v, %v", got, err)
		}
	}
	other := change
	other.Name = "Other"
	var failure VMError
	if _, err := loadLocalDatastoreRecord(path, other); !errors.As(err, &failure) || failure.Code != "local_datastore_conflict" {
		t.Fatalf("changed request: %v", err)
	}
	for _, raw := range []string{"", "{", "{}", "null", `{"change":null}`, `{"change":{"name":"Test"}}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLocalDatastoreRecord(path, change); !errors.As(err, &failure) || failure.Code != "local_datastore_unconfirmed" {
			t.Fatalf("incomplete record %q: %v", raw, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != raw {
			t.Fatalf("record overwritten: %q, %v", data, err)
		}
	}
}

func TestZFSReplayRequiresRecordedRevision(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	dir := t.TempDir()
	plan := storage.ZFSPoolCreatePlan{Name: "tank", Layout: "single", Disks: []storage.ZFSPoolDiskRef{
		{ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)},
	}}
	for _, raw := range []string{"", "{", "{}", "null", `{"revision":null}`, `{"revision":""}`} {
		if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := createZFSPoolWithRecord(t.Context(), dir, id, plan,
			func(context.Context, string, storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
				t.Fatal("incomplete record reached pool creation")
				return storage.ZFSPoolCreated{}, nil
			})
		var failure VMError
		if !errors.As(err, &failure) || failure.Code != "zfs_pool_create_unconfirmed" {
			t.Fatalf("incomplete record %q: %v", raw, err)
		}
	}
}
