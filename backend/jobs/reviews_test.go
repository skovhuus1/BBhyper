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

	org := owner.OrganizationID
	add := func(count int, status string) {
		t.Helper()
		_, err := db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status)
			SELECT gen_random_uuid(),$1,$2,$3,'vm.create','{}',$4 FROM generate_series(1,$5::int)`, org, owner.ID, host, status, count)
		must(err)
	}
	dashboard := func(page int) DashboardPage {
		t.Helper()
		d, err := service.JobDashboard(ctx, org, "host", host, "", page)
		must(err)
		return d
	}
	add(1, "failed")
	old := dashboard(0).Reviews[0]
	add(28, "completed")
	for n := 29; n <= 31; n++ {
		add(1, "completed")
		d := dashboard(0)
		if d.Total != 1 || len(d.Reviews) != 1 || d.Reviews[0].ID != old.ID || len(d.Recent) != 30 || (d.Recent[29].ID == old.ID) != (n == 29) {
			t.Fatalf("lost review after %d newer jobs", n)
		}
	}
	legacy, err := service.Dashboard(ctx, org)
	must(err)
	if len(legacy) != 31 || legacy[30].ID != old.ID {
		t.Fatal("old client lost open review")
	}
	add(30, "failed")
	firstPage, last := dashboard(0), dashboard(1)
	if firstPage.Total != 31 || len(firstPage.Reviews) != 30 || last.Page != 1 || len(last.Reviews) != 1 || last.Reviews[0].ID != old.ID {
		t.Fatal("review boundary")
	}
	seen := map[string]bool{old.ID: true}
	for _, j := range firstPage.Reviews {
		if seen[j.ID] || j.ReviewAlertID == "" {
			t.Fatal("duplicate or resolved review")
		}
		seen[j.ID] = true
	}
	for _, filter := range []struct{ org, host, prefix string }{{otherOrg, host, ""}, {org, compute.NewID(), ""}, {org, host, "network."}} {
		d, err := service.JobDashboard(ctx, filter.org, "host", filter.host, filter.prefix, 0)
		must(err)
		if d.Total != 0 || len(d.Reviews) != 0 || len(d.Recent) != 0 {
			t.Fatal("dashboard filter leak")
		}
	}
	must(alerts.Acknowledge(ctx, owner, old.ReviewAlertID))
	if d := dashboard(1); d.Total != 30 || d.Page != 0 || len(d.Reviews) != 30 {
		t.Fatal("did not clamp after acknowledgement")
	}

	t.Run("UpdateJobBeyondHistory", func(t *testing.T) {
		download := compute.NewID()
		_, err := db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,kind,request,status)
			VALUES($1,$2,$3,'update.download','{}','completed')`, download, org, owner.ID)
		must(err)
		_, err = db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,kind,request,status)
			SELECT gen_random_uuid(),$1,$2,'update.download','{}','completed' FROM generate_series(1,30)`, org, owner.ID)
		must(err)
		history, err := service.UpdateDownloads(ctx, org)
		must(err)
		if len(history) != 30 {
			t.Fatal("download history size")
		}
		for _, j := range history {
			if j.ID == download {
				t.Fatal("expected job outside history")
			}
		}
		j, err := service.UpdateJob(ctx, org, download)
		must(err)
		if j.ID != download || j.Status != "completed" {
			t.Fatal("lost download")
		}
		for _, q := range [][2]string{{otherOrg, download}, {org, id}, {org, "invalid"}} {
			if _, err := service.UpdateJob(ctx, q[0], q[1]); !errors.Is(err, ErrNotFound) {
				t.Fatalf("invalid update lookup: %v", err)
			}
		}
	})
}
