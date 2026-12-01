package inventory

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/update-engine"
)

func TestUpdateInstallationsDatabase(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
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
	var owner, other, site, host string
	const agentID = "0c8658ae-7c9a-4a05-a347-ac68f7e8057a"
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('update receipt lab') RETURNING id::text").Scan(&owner))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('another update receipt lab') RETURNING id::text").Scan(&other))
	must(db.QueryRow(ctx, "INSERT INTO datacenters (organization_id,name) VALUES ($1,'lab') RETURNING id::text", owner).Scan(&site))
	must(db.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,$3,'node','https://fixture.invalid','node','1.2.0','6.12','{}','reachable',now(),now()) RETURNING id::text`,
		owner, site, agentID).Scan(&host))
	first := time.Now().UTC().Truncate(time.Second)
	inspection := agent.Snapshot{Kernel: "6.12.1", UpdateInstall: &update.NodeInstallReceipt{PlanID: strings.Repeat("a", 64),
		ManifestID: strings.Repeat("b", 64), Channel: "stable", PreviousVersion: "1.1.0", Version: "1.2.0"}}
	for _, when := range []time.Time{first, first.Add(time.Minute)} {
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, when, inspection) }))
	}
	s := &Service{db: db}
	contacts, err := s.UpdateInstallations(ctx, owner)
	must(err)
	if len(contacts) != 1 || contacts[0].HostID != host || contacts[0].Host != "node" || contacts[0].NodeInstallReceipt != *inspection.UpdateInstall ||
		contacts[0].Kernel != inspection.Kernel || !contacts[0].ObservedAt.Equal(first) {
		t.Fatalf("expected the first observation of one approved plan: %+v", contacts)
	}
	otherContacts, err := s.UpdateInstallations(ctx, other)
	must(err)
	if len(otherContacts) != 0 {
		t.Fatalf("another organization received update observations: %+v", otherContacts)
	}

	var actor, outsideHost string
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'late-receipt@example.test','fixture')
		RETURNING id::text`, owner).Scan(&actor))
	must(db.QueryRow(ctx, `WITH site AS (
		INSERT INTO datacenters (organization_id,name) VALUES ($1,'other lab') RETURNING id
	) INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'other node','https://fixture.invalid','node','1.2.0','6.12','{}','reachable',now(),now()
		FROM site RETURNING id::text`, other).Scan(&outsideHost))
	jobID := compute.NewID()
	receipt := update.BootNodeUpdate{PlanID: inspection.UpdateInstall.PlanID, Channel: "stable", State: "installed", Version: "1.2.0",
		ScheduledBoot: compute.NewID(), OperationID: jobID}
	request := jobs.BootUpdateRequest{BootNodeCommand: update.BootNodeCommand{Action: "reboot", PlanID: receipt.PlanID,
		Revision: update.ObserveBootNode(nil).Revision, OperationID: jobID}}
	_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status,error_code,finished_at)
		VALUES ($1,$2,$3,$4,$5,$6,'recovery_required','update_boot_interrupted',now())`, jobID, owner, actor, host, jobs.BootUpdate, request)
	must(err)
	report := func(hostID string, observation update.BootNodeObservation) {
		t.Helper()
		snapshot := agent.Snapshot{Capabilities: agent.Capabilities{BootUpdates: true}, UpdateBoot: &observation}
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, hostID, time.Now(), snapshot) }))
	}
	observeStatus := func(want string) {
		t.Helper()
		var status string
		must(db.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1`, jobID).Scan(&status))
		if status != want {
			t.Fatalf("late receipt left job in %s, expected %s", status, want)
		}
	}
	valid := update.ObserveBootNode(&receipt)
	report(outsideHost, valid)
	wrong := receipt
	wrong.PlanID = strings.Repeat("d", 64)
	report(host, update.ObserveBootNode(&wrong))
	wrong = receipt
	wrong.State = "not_scheduled"
	report(host, update.ObserveBootNode(&wrong))
	observeStatus("recovery_required")

	locked, err := db.Begin(ctx)
	must(err)
	defer locked.Rollback(ctx)
	_, err = locked.Exec(ctx, `SELECT id FROM jobs WHERE id=$1 FOR UPDATE`, jobID)
	must(err)
	report(host, valid)
	must(locked.Rollback(ctx))
	observeStatus("recovery_required")

	report(host, valid)
	report(host, valid)
	observeStatus("completed")
	var saved update.BootNodeUpdate
	var errCode string
	var completed int
	must(db.QueryRow(ctx, `SELECT result,error_code FROM jobs WHERE id=$1`, jobID).Scan(&saved, &errCode))
	must(db.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id=$1 AND status='completed'`, jobID).Scan(&completed))
	if saved != receipt || errCode != "" || completed != 1 {
		t.Fatalf("expected one completion event and the authenticated result: %+v %q %d", saved, errCode, completed)
	}
}
