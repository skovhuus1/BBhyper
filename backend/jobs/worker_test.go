package jobs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/update-engine"
)

func TestInvalidHostRequestsDoNotRetryAsUnreachable(t *testing.T) {
	for kind, expected := range map[string]string{
		ImportVM: "invalid_vm_import", ExportVM: "invalid_vm_export",
		MoveVMStorage: "invalid_vm_storage_move",
	} {
		code, retry := failure(kind, agent.VMError{Code: expected})
		if retry || code != expected {
			t.Errorf("%s: got %q retry=%t, want %q without retry", kind, code, retry, expected)
		}
		if code, retry = failure(kind, io.ErrUnexpectedEOF); !retry || code != "host_unavailable" {
			t.Errorf("%s: lost transport retry: %q retry=%t", kind, code, retry)
		}
	}
}

func TestJobQueueWakesReadyKinds(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(migrations.Apply(ctx, db, logger))
	var actor auth.User
	var host string
	seed := compute.NewID()
	must(db.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Worker fixture') RETURNING id::text`).Scan(&actor.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text`,
		actor.OrganizationID, seed+"@example.test").Scan(&actor.ID))
	must(db.QueryRow(ctx, `WITH location AS (
		INSERT INTO datacenters (organization_id,name) VALUES ($1,'Worker fixture') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test node','https://fixture.invalid','fixture','0.1.0','6.12','{}','reachable',now(),now()
		FROM location RETURNING id::text`, actor.OrganizationID).Scan(&host))

	started, release := make(chan struct{}), make(chan struct{})
	service := &Service{db: db, downloadUpdate: func(work context.Context, _, manifest string) (*update.StagedUpdate, error) {
		close(started)
		select {
		case <-work.Done():
			return nil, work.Err()
		case <-release:
			return &update.StagedUpdate{ID: manifest}, nil
		}
	}}
	t.Run("history", func(t *testing.T) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		// All rows share a timestamp. Pagination must neither skip nor repeat a tie.
		_, err := db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status)
			SELECT gen_random_uuid(),$1,$2,$3,$4,'{}','completed' FROM generate_series(1,31)`,
			actor.OrganizationID, actor.ID, host, PowerVM)
		must(err)
		first, err := service.History(ctx, actor.OrganizationID, "", "completed")
		must(err)
		if len(first.Jobs) != 30 || first.Next != first.Jobs[29].ID {
			t.Fatalf("bad first page: %d, %q", len(first.Jobs), first.Next)
		}
		last, err := service.History(ctx, actor.OrganizationID, first.Next, "completed")
		must(err)
		if len(last.Jobs) != 1 || last.Jobs[0].ID <= first.Next || last.Next != "" {
			t.Fatal("bad timestamp tie boundary")
		}
		other, err := service.History(ctx, actor.OrganizationID, compute.NewID(), "")
		must(err)
		if len(other.Jobs) != 0 {
			t.Fatal("unknown cursor exposed jobs")
		}
		for _, invalid := range [][2]string{{"bad", ""}, {"", "bogus"}} {
			if _, err := service.History(ctx, actor.OrganizationID, invalid[0], invalid[1]); err != ErrInvalid {
				t.Fatal("invalid history query accepted")
			}
		}
	})
	current, future, expired := compute.NewID(), compute.NewID(), compute.NewID()
	request := UpdateDownloadRequest{Channel: "stable", ManifestID: strings.Repeat("a", 64)}
	_, err = service.SubmitUpdateDownload(ctx, actor, current, request)
	must(err)
	_, err = service.SubmitUpdateDownload(ctx, actor, future, request)
	must(err)
	_, err = db.Exec(ctx, `UPDATE jobs SET available_at=now()+interval '1 hour' WHERE id=$1`, future)
	must(err)
	_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status,attempts,lease_token,lease_until)
		VALUES ($1,$2,$3,$4,$5,'{}','running',$6,gen_random_uuid(),now()-interval '1 second')`,
		expired, actor.OrganizationID, actor.ID, host, BootUpdate, maxAttempts)
	must(err)
	stuck := compute.NewID()
	_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status,attempts,error_code)
		VALUES ($1,$2,$3,$4,$5,'{}','retrying',$6,'host_busy')`,
		stuck, actor.OrganizationID, actor.ID, host, DeleteISO, maxAttempts)
	must(err)
	recoverable, err := service.readyKinds(ctx, []string{DeleteISO})
	must(err)
	if !slices.Contains(recoverable, DeleteISO) {
		t.Fatal("exhausted retry would remain invisible to the worker")
	}
	ready, err := service.readyKinds(ctx, []string{DownloadUpdate, BootUpdate, PowerVM})
	must(err)
	if len(ready) != 2 || !slices.Contains(ready, DownloadUpdate) || !slices.Contains(ready, BootUpdate) {
		t.Fatalf("unexpected ready kinds: %v", ready)
	}

	work, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(work, logger, DownloadUpdate, BootUpdate, PowerVM, DeleteISO)
	}()
	defer func() { stop(); <-done }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the queued download did not start")
	}
	waitFor := func(id, status string) Detail {
		t.Helper()
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			detail, err := service.Get(ctx, actor.OrganizationID, id)
			must(err)
			if detail.Status == status {
				return detail
			}
			select {
			case <-ctx.Done():
				t.Fatalf("job remained %s waiting for %s", detail.Status, status)
			case <-tick.C:
			}
		}
	}
	if job := waitFor(stuck, "recovery_required"); job.ErrorCode != "iso_delete_unconfirmed" || len(job.Events) != 1 {
		t.Fatalf("exhausted retry was not reconciled: %+v", job)
	}
	recovery := waitFor(expired, "recovery_required")
	if recovery.ErrorCode != unknownResult(BootUpdate) || len(recovery.Events) != 1 || recovery.Events[0].Status != "recovery_required" {
		t.Fatalf("the expired lease was not reconciled: %+v", recovery)
	}
	close(release)
	waitFor(current, "completed")
	pending, err := service.Get(ctx, actor.OrganizationID, future)
	must(err)
	if pending.Status != "queued" || pending.Attempts != 0 {
		t.Fatalf("the delayed download ran prematurely: %+v", pending)
	}
}
