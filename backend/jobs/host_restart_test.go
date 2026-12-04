package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/update-engine"
)

func TestHostRestartQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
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
	var owner auth.User
	var otherOrg, host string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Host restart fixture') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Foreign host restart fixture') RETURNING id::text").Scan(&otherOrg))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text`,
		owner.OrganizationID, compute.NewID()+"@example.test").Scan(&owner.ID))
	boot := compute.NewID()
	must(db.QueryRow(ctx, `WITH site AS (INSERT INTO datacenters (organization_id,name) VALUES ($1,'Test site') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test host','https://fixture.invalid','fixture','0.1.0','6.12',
			jsonb_build_object('hostRestartBootId',$2::text),'reachable',now(),now() FROM site RETURNING id::text`,
		owner.OrganizationID, boot).Scan(&host))
	command := update.HostRestartCommand{OperationID: compute.NewID(), BootID: boot}
	confirmed := update.HostRestartReceipt{HostRestartCommand: command, ApprovedAt: time.Now().UTC(), State: "scheduled"}
	service := &Service{db: db, controlHostRestart: func(_ context.Context, org, destination string, received update.HostRestartCommand) (update.HostRestartReceipt, error) {
		if org != owner.OrganizationID || destination != host || received != command {
			t.Fatalf("restart approved for another host or boot: %s %s %+v", org, destination, received)
		}
		return confirmed, nil
	}}
	if _, err := service.SubmitHostRestart(ctx, auth.User{ID: owner.ID, OrganizationID: otherOrg}, host, command); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a foreign organization could submit a restart: %v", err)
	}
	stale := command
	stale.BootID = compute.NewID()
	expectCode := func(err error, code string) {
		t.Helper()
		var failure agent.VMError
		if !errors.As(err, &failure) || failure.Code != code {
			t.Fatalf("wanted %s, got %v", code, err)
		}
	}
	_, err = service.SubmitHostRestart(ctx, owner, host, stale)
	expectCode(err, "host_restart_changed")
	_, err = db.Exec(ctx, `UPDATE host_connections SET boot_update='{"update":{"state":"scheduled"}}' WHERE id=$1`, host)
	must(err)
	_, err = service.SubmitHostRestart(ctx, owner, host, command)
	expectCode(err, "host_restart_update_pending")
	_, err = db.Exec(ctx, "UPDATE host_connections SET boot_update=NULL WHERE id=$1", host)
	must(err)
	_, err = service.SubmitHostRestart(ctx, owner, host, command)
	must(err)
	_, err = service.SubmitHostRestart(ctx, owner, host, command)
	must(err)
	_, err = service.SubmitHostRestart(ctx, owner, host, update.HostRestartCommand{OperationID: compute.NewID(), BootID: boot})
	expectCode(err, "host_restart_pending")
	job, lease, err := service.claim(ctx, RestartHost)
	must(err)
	must(service.execute(ctx, job, lease))
	waiting, err := service.Get(ctx, owner.OrganizationID, command.OperationID)
	must(err)
	if waiting.Status != "queued" || waiting.Phase != hostRestartWaiting {
		t.Fatalf("a queued reboot was treated as completed: %+v", waiting)
	}
	// Management can go down during a retry, leaving a lease in PostgreSQL
	// even though the next Linux boot already observed the accepted restart.
	_, err = db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1", command.OperationID)
	must(err)
	job, lease, err = service.claim(ctx, RestartHost)
	must(err)
	if job.ID != command.OperationID || job.Status != "running" || lease == "" {
		t.Fatalf("expected the restarted operation to have an active worker lease: %+v", job)
	}
	completed := confirmed
	completed.State, completed.NewBootID = "completed", compute.NewID()
	observe := func(hostID string, receipt update.HostRestartReceipt) {
		t.Helper()
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return ReconcileObservedHostRestart(ctx, tx, hostID, receipt) }))
	}
	observe(compute.NewID(), completed)
	mismatched := completed
	mismatched.BootID = compute.NewID()
	observe(host, mismatched)
	var status string
	var stillLeased bool
	must(db.QueryRow(ctx, "SELECT status, lease_token=$2 AND lease_until>now() FROM jobs WHERE id=$1", job.ID, lease).
		Scan(&status, &stillLeased))
	if status != "running" || !stillLeased {
		t.Fatalf("an unrelated receipt changed the running operation: %s, leased=%t", status, stillLeased)
	}
	observe(host, completed)
	// The old worker returns its earlier scheduled status after inventory
	// persisted the final receipt. It must not move the job back to queued.
	must(service.execute(ctx, job, lease))
	var newBoot string
	var leaseCleared bool
	must(db.QueryRow(ctx, `SELECT status, COALESCE(result->>'newBootId',''),
		lease_token IS NULL AND lease_until IS NULL AND finished_at IS NOT NULL FROM jobs WHERE id=$1`, job.ID).
		Scan(&status, &newBoot, &leaseCleared))
	if status != "completed" || newBoot != completed.NewBootID || !leaseCleared {
		t.Fatalf("inventory did not settle the leased restart: status %s, boot %s, lease cleared %t", status, newBoot, leaseCleared)
	}
	observe(host, completed)
	var completions int
	must(db.QueryRow(ctx, "SELECT count(*) FROM job_events WHERE job_id=$1 AND status='completed'", job.ID).Scan(&completions))
	if completions != 1 {
		t.Fatalf("got %d completion events for one restart", completions)
	}
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='unreachable',capabilities='{}' WHERE id=$1", host)
	must(err)
	replay, err := service.SubmitHostRestart(ctx, owner, host, command)
	must(err)
	if replay.ID != command.OperationID || replay.Status != "completed" {
		t.Fatalf("the acknowledged operation did not survive a reconnect: %+v", replay)
	}
}
