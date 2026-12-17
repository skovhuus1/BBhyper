package jobs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/notifications"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestReviewAcknowledgement(t *testing.T) {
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
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Review fixture') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Foreign host restart fixture') RETURNING id::text").Scan(&otherOrg))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text`,
		owner.OrganizationID, compute.NewID()+"@example.test").Scan(&owner.ID))
	boot := compute.NewID()
	must(db.QueryRow(ctx, `WITH site AS (INSERT INTO datacenters (organization_id,name) VALUES ($1,'Test site') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test host','https://fixture.invalid','fixture','0.1.0','6.12',
			jsonb_build_object('hostRestartBootId',$2::text),'reachable',now(),now() FROM site RETURNING id::text`,
		owner.OrganizationID, boot).Scan(&host))
	service := &Service{db: db}
	alerts := notifications.New(db, nil, "")
	id := compute.NewID()
	_, err = db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status)
 VALUES($1,$2,$3,$4,'vm.create','{}','failed')`, id, owner.OrganizationID, owner.ID, host)
	must(err)
	current := func() DashboardJob {
		t.Helper()
		items, err := service.Dashboard(ctx, owner.OrganizationID)
		must(err)
		if len(items) != 1 || items[0].ID != id {
			t.Fatalf("unexpected jobs: %+v", items)
		}
		return items[0]
	}
	other, err := service.Dashboard(ctx, otherOrg)
	must(err)
	if len(other) != 0 {
		t.Fatal("cross-organization job leak")
	}
	first := current().ReviewAlertID
	if first == "" {
		t.Fatal("missing failed job")
	}
	must(alerts.Acknowledge(ctx, owner, first))
	if j := current(); j.ReviewAlertID != "" || j.Status != "failed" {
		t.Fatalf("incorrect acknowledged job: %+v", j)
	}
	for _, state := range []string{"queued", "recovery_required"} {
		_, err = db.Exec(ctx, "UPDATE jobs SET status=$2 WHERE id=$1", id, state)
		must(err)
	}
	must(alerts.Acknowledge(ctx, owner, first))
	second := current().ReviewAlertID
	if second == "" || second == first {
		t.Fatal("retry must open an independent incident")
	}
	must(alerts.Acknowledge(ctx, owner, second))
	if j := current(); j.ReviewAlertID != "" || j.Status != "recovery_required" {
		t.Fatal("acknowledgement changed recovery state")
	}
}
