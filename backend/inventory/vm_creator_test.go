package inventory

import (
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestInventoryVMCreator(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_RESOURCE_ALERTS_DB")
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('VM creator test') RETURNING id::text")
	other := id("INSERT INTO organizations (name) VALUES ('Other VM creator test') RETURNING id::text")
	host := func(org, name string) string {
		t.Helper()
		site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,$2) RETURNING id::text", org, name)
		agentID := compute.NewID()
		return id(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
			hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,$3,$4,$5,'fixture','1','6.12','{}','reachable',now(),now()) RETURNING id::text`,
			org, site, agentID, name, "https://"+agentID+".fixture.invalid")
	}
	origin := host(org, "Origin host")
	moved := host(org, "Current host")
	foreignHost := host(other, "Foreign host")
	username := "operator_" + compute.NewID()[:8]
	operator := id("INSERT INTO users (organization_id,username,password_hash) VALUES ($1,$2,'test') RETURNING id::text", org, username)
	legacy := id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
		org, compute.NewID()+"@fixture.invalid")
	foreignActor := id("INSERT INTO users (organization_id,username,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
		other, "foreign_"+compute.NewID()[:8])

	cases := []struct {
		name, kind, status, jobOrg, jobHost, actor, observedHost, resourceKind, want string
	}{
		{"Created", "vm.create", "completed", org, origin, operator, origin, "vm", username},
		{"Created with media", "vm.create-with-media", "completed", org, origin, operator, origin, "vm", username},
		{"Imported and moved", "vm.import", "completed", org, origin, operator, moved, "vm", username},
		{"Restored", "backup.restore", "completed", org, origin, operator, origin, "vm", username},
		{"Incomplete", "vm.create", "retrying", org, origin, operator, origin, "vm", ""},
		{"Operation", "vm.power", "completed", org, origin, operator, origin, "vm", ""},
		{"Legacy account", "vm.create", "completed", org, origin, legacy, origin, "vm", ""},
		{"Foreign job", "vm.create", "completed", other, foreignHost, foreignActor, origin, "vm", ""},
		{"Foreign actor", "vm.create", "completed", org, origin, foreignActor, origin, "vm", ""},
		{"Non-VM", "vm.create", "completed", org, origin, operator, origin, "storage", ""},
		{"Locally created", "", "", "", "", "", moved, "vm", ""},
		{"Non-UUID resource", "", "", "", "", "", moved, "container", ""},
	}
	for _, entry := range cases {
		external := compute.NewID()
		if entry.resourceKind == "container" {
			external = "local-container"
		}
		if entry.kind != "" {
			_, err := db.Exec(ctx, `INSERT INTO jobs (id,organization_id,host_id,actor_id,kind,status,request)
				VALUES ($1,$2,$3,$4,$5,$6,'{}')`, external, entry.jobOrg, entry.jobHost, entry.actor, entry.kind, entry.status)
			must(err)
		}
		resource := agent.Resource{Kind: entry.resourceKind, ExternalID: external, Name: entry.name, Status: "stopped"}
		_, err := db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,$2,$3,$4,now())`, entry.observedHost, entry.resourceKind, external, resource)
		must(err)
	}
	items, err := New(db, nil, nil, 0).List(ctx, org)
	must(err)
	got := make(map[string]string, len(items.Resources))
	for _, resource := range items.Resources {
		got[resource.Name] = resource.CreatedBy
	}
	for _, entry := range cases {
		if name, ok := got[entry.name]; !ok || name != entry.want {
			t.Errorf("%s creator = %q, present = %t, want %q", entry.name, name, ok, entry.want)
		}
	}
}
