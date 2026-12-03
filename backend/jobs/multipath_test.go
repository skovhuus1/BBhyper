package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestMultipathChangeQueue(t *testing.T) {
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
	org := value("INSERT INTO organizations (name) VALUES ('SAN path lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: value(
		"INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text", org, "san-"+org+"@example.org")}
	foreign := auth.User{OrganizationID: value("INSERT INTO organizations (name) VALUES ('Other SAN path lab') RETURNING id::text")}
	site := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'SAN path lab') RETURNING id::text", org)
	revision := strings.Repeat("a", 64)
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'SAN host','https://fixture.invalid','fixture','1','6.12',
		jsonb_build_object('multipath',jsonb_build_object('state','available','maps',jsonb_build_array(
		jsonb_build_object('wwid','lun-1','managed',true,'paths',jsonb_build_array(
		jsonb_build_object('name','sda','revision',$3::text),jsonb_build_object('name','sdb','revision',$3::text)))))),
		'reachable',now(),now()) RETURNING id::text`, org, site, revision)

	change := storage.MultipathPathChange{WWID: "lun-1", Path: "sda", Revision: revision, Action: "fail"}
	other := storage.MultipathPathChange{WWID: "lun-1", Path: "sdb", Revision: revision, Action: "fail"}
	operation := compute.NewID()
	calls := 0
	service := &Service{db: db, changeMultipath: func(_ context.Context, organization, hostID, id string,
		input storage.MultipathPathChange,
	) (storage.MultipathPathResult, error) {
		if organization != org || hostID != host || id != operation || input != change {
			t.Fatalf("worker acted on a different path: %+v", input)
		}
		calls++
		if calls == 1 {
			return storage.MultipathPathResult{}, agent.VMError{Code: "multipath_unconfirmed"}
		}
		return storage.MultipathPathResult{MultipathPathChange: input, DMState: "failed"}, nil
	}}
	if _, err := service.SubmitMultipathChange(ctx, actor, host, operation, change, other.Path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted a different path as confirmation: %v", err)
	}
	stale := change
	stale.Revision = strings.Repeat("b", 64)
	if _, err := service.SubmitMultipathChange(ctx, actor, host, operation, stale, change.Path); !errors.Is(err, ErrMultipathUnsupported) {
		t.Fatalf("accepted a stale path revision: %v", err)
	}
	if _, err := service.SubmitMultipathChange(ctx, foreign, host, operation, change, change.Path); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the other organization could find the LUN: %v", err)
	}
	queued, err := service.SubmitMultipathChange(ctx, actor, host, operation, change, change.Path)
	must(err)
	if queued.Status != "queued" || queued.ID != operation {
		t.Fatalf("unexpected path job: %+v", queued)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", operation, maxAttempts-1)
	must(err)
	run := func() Detail {
		t.Helper()
		claimed, lease, err := service.claim(ctx, ChangeMultipath)
		must(err)
		must(service.execute(ctx, claimed, lease))
		detail, err := service.Get(ctx, org, operation)
		must(err)
		return detail
	}
	if detail := run(); detail.Status != "recovery_required" || detail.ErrorCode != "multipath_unconfirmed" {
		t.Fatalf("path change lost its recovery state: %+v", detail)
	}
	if _, err := service.SubmitMultipathChange(ctx, actor, host, compute.NewID(), other, other.Path); !errors.Is(err, ErrMultipathBusy) {
		t.Fatalf("accepted a competing path change for a LUN under recovery: %v", err)
	}
	if err := service.ResumeMultipathChange(ctx, foreign, operation); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign organization found the queued path operation: %v", err)
	}
	must(service.ResumeMultipathChange(ctx, actor, operation))
	if detail := run(); detail.Status != "completed" || calls != 2 {
		t.Fatalf("same operation did not complete after recovery: %+v, calls %d", detail, calls)
	}
	if replay, err := service.SubmitMultipathChange(ctx, actor, host, operation, change, change.Path); err != nil || replay.Status != "completed" {
		t.Fatalf("repeat did not reuse the completed path change: %+v, %v", replay, err)
	}
}
