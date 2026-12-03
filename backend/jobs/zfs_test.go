package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestZFSChangeQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	value := func(query string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	org := value("INSERT INTO organizations (name) VALUES ('ZFS jobs lab') RETURNING id::text")
	other := value("INSERT INTO organizations (name) VALUES ('Other ZFS jobs lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: value(
		"INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'zfs-'||$1::text||'@example.org','test') RETURNING id::text", org)}
	foreign := auth.User{OrganizationID: other}
	site := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'ZFS lab') RETURNING id::text", org)
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'ZFS host','https://fixture.invalid','fixture','1','6.12',
		'{"zfs":{"datasetChanges":true}}','reachable',now(),now()) RETURNING id::text`, org, site)
	id := compute.NewID()
	snapshotID := compute.NewID()
	change := storage.ZFSChange{PoolGUID: "1", DatasetGUID: "2", Dataset: "testpool/docs",
		Action: "compression", PreviousCompression: "off", Compression: "lz4"}
	snapshot := storage.ZFSChange{PoolGUID: "1", DatasetGUID: "2", Dataset: "testpool/docs",
		Action: "snapshot", Snapshot: "baseline"}
	calls := 0
	service := &Service{db: db, changeZFSDataset: func(_ context.Context, organization, target, request string, input storage.ZFSChange) (storage.ZFSChangeResult, error) {
		if organization != org || target != host || request != id || input != change {
			t.Fatal("worker received a different ZFS target, operation identifier or request")
		}
		calls++
		if calls == 1 {
			return storage.ZFSChangeResult{}, agent.VMError{Code: "zfs_change_unconfirmed"}
		}
		return storage.ZFSChangeResult{DatasetGUID: change.DatasetGUID, Compression: change.Compression}, nil
	}}
	first, err := service.SubmitZFSChange(ctx, actor, host, id, change)
	must(err)
	if first.HostID != host || first.ID != id || first.Status != "queued" {
		t.Fatalf("unexpected ZFS job: %+v", first)
	}
	_, err = service.SubmitZFSChange(ctx, actor, host, id, change)
	must(err)
	if _, err := service.SubmitZFSChange(ctx, actor, host, id, snapshot); !errors.Is(err, ErrConflict) {
		t.Fatalf("operation identifier was reused for an altered request: %v", err)
	}
	if _, err := service.SubmitZFSChange(ctx, foreign, host, snapshotID, snapshot); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign organization found the host: %v", err)
	}
	if _, err := service.SubmitZFSChange(ctx, actor, host, snapshotID, snapshot); !errors.Is(err, ErrZFSChangeBusy) {
		t.Fatalf("competing snapshot entered the dataset queue: %v", err)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", id, maxAttempts-1)
	must(err)
	claimed, lease, err := service.claim(ctx, ChangeZFSDataset)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err := service.Get(ctx, org, id)
	must(err)
	if detail.Status != "recovery_required" || detail.ErrorCode != "zfs_change_unconfirmed" {
		t.Fatalf("unconfirmed change lost its recovery state: %+v", detail)
	}
	if _, err := service.SubmitZFSChange(ctx, actor, host, snapshotID, snapshot); !errors.Is(err, ErrZFSChangeBusy) {
		t.Fatalf("competing snapshot entered during recovery: %v", err)
	}
	if err := service.ResumeZFSChange(ctx, foreign, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign organization reached a recovery action: %v", err)
	}
	must(service.ResumeZFSChange(ctx, actor, id))
	claimed, lease, err = service.claim(ctx, ChangeZFSDataset)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, id)
	must(err)
	if detail.Status != "completed" || calls != 2 || len(detail.Events) != 6 ||
		value("SELECT result->>'compression' FROM jobs WHERE id=$1", id) != change.Compression ||
		value("SELECT count(*)::text FROM audit_logs WHERE subject_id=$1 AND action=$2", id, ChangeZFSDataset+".resume") != "1" {
		t.Fatalf("resumed change did not finish with its result and audit: %+v", detail)
	}
	_, err = service.SubmitZFSChange(ctx, actor, host, snapshotID, snapshot)
	must(err)
	_, err = db.Exec(ctx, "UPDATE host_connections SET capabilities='{}' WHERE id=$1", host)
	must(err)
	if _, err := service.SubmitZFSChange(ctx, actor, host, compute.NewID(), change); !errors.Is(err, ErrZFSChangeBusy) {
		t.Fatalf("active snapshot no longer protected its dataset: %v", err)
	}
	snapshot.DatasetGUID = "3"
	if _, err := service.SubmitZFSChange(ctx, actor, host, compute.NewID(), snapshot); !errors.Is(err, ErrZFSChangeUnsupported) {
		t.Fatalf("new operation was accepted for an older agent: %v", err)
	}
	replayed, err := service.SubmitZFSChange(ctx, actor, host, id, change)
	must(err)
	if replayed.Status != "completed" {
		t.Fatalf("an older agent invalidated a previously confirmed job: %+v", replayed)
	}
}
