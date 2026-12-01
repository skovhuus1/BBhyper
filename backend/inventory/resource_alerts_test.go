package inventory

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/notifications"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestInventoryResourceAlerts(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_RESOURCE_ALERTS_DB")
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('resource alerts') RETURNING id::text")
	other := id("INSERT INTO organizations (name) VALUES ('other resource alerts') RETURNING id::text")
	site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'primary') RETURNING id::text", org)
	agentID, vmID, storageID := compute.NewID(), compute.NewID(), compute.NewID()
	host := id(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,$3,'Threshold host','https://fixture.invalid','fixture','1','6.12','{}','reachable',now(),now()) RETURNING id::text`, org, site, agentID)
	service := notifications.New(db, nil, "")
	base := time.Now().UTC().Truncate(30 * time.Second).Add(-10 * time.Minute)
	var current, reset = strings.Repeat("a", 64), strings.Repeat("b", 64)
	diskTotal := int64(10000)
	vm, storage := agent.Resource{Kind: "vm", ExternalID: vmID, Name: "Threshold guest", Node: "fixture"},
		agent.Resource{Kind: "storage", ExternalID: storageID, Name: "Threshold storage", Node: "fixture"}
	type frame struct {
		seconds               int64
		generation            string
		busy, total           int64
		pressure              *float64
		vmState, storageState string
		diskUsed              *int64
	}
	store := func(f frame) {
		t.Helper()
		at := base.Add(time.Duration(f.seconds) * time.Second)
		snap := agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "fixture", Version: "1", Kernel: "6.12",
			Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "fixture", Node: "fixture", Status: "online",
				MemoryPressure: f.pressure, Metrics: &agent.MetricCounters{Generation: f.generation, ClockMicros: (f.seconds + 1) * 1e6,
					CPU: &agent.ProcessorCounters{Busy: f.busy, Total: f.total}}}},
		}
		if f.vmState != "" {
			vm.Status = f.vmState
			snap.Capabilities.QEMU.Available = true
			snap.Resources = append(snap.Resources, vm)
		}
		if f.storageState != "" {
			storage.Status, storage.DiskBytes, storage.TotalDisk = f.storageState, f.diskUsed, nil
			if f.diskUsed != nil {
				storage.TotalDisk = &diskTotal
			}
			snap.Capabilities.Storage.Available = true
			snap.Resources = append(snap.Resources, storage)
		}
		must(snap.Validate())
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, at, snap) }))
	}
	active := func(kinds ...string) map[string]notifications.Alert {
		t.Helper()
		rows, _, err := service.ListAlerts(ctx, org, "", false)
		must(err)
		if len(rows) != len(kinds) {
			t.Fatalf("got %+v, want active %v", rows, kinds)
		}
		found := make(map[string]notifications.Alert)
		for _, row := range rows {
			found[row.Kind] = row
		}
		for _, kind := range kinds {
			if _, ok := found[kind]; !ok {
				t.Fatalf("missing active %s", kind)
			}
		}
		return found
	}
	low, high, middle := 2.0, 12.0, 8.0
	lowUsage, fullUsage, mediumUsage := int64(8000), int64(9200), int64(8700)
	store(frame{0, current, 100, 200, &low, "running", "available", &lowUsage})
	active()
	store(frame{30, current, 390, 500, &high, "stopped", "available", &fullUsage})
	active("host.memory-pressure", "storage.capacity")
	store(frame{60, current, 670, 800, &middle, "crashed", "unavailable", nil})
	open := active("host.memory-pressure", "storage.capacity", "host.cpu-high", "vm.crashed", "storage.unavailable")
	if open["host.cpu-high"].SubjectID != host || open["vm.crashed"].Severity != "critical" ||
		open["vm.crashed"].Source != "Threshold guest" || open["storage.unavailable"].Severity != "critical" {
		t.Fatalf("unexpected alert metadata: %+v", open)
	}
	if open["vm.crashed"].SubjectID != id("SELECT id::text FROM host_resources WHERE host_id=$1 AND external_id=$2", host, vmID) {
		t.Fatal("VM alarm does not link to its inventory resource")
	}
	store(frame{90, current, 950, 1100, nil, "unknown", "", nil})
	repeated := active("host.memory-pressure", "storage.capacity", "host.cpu-high", "vm.crashed", "storage.unavailable")
	if repeated["host.cpu-high"].Observations != 2 || repeated["host.cpu-high"].ID != open["host.cpu-high"].ID ||
		repeated["host.memory-pressure"].Observations != 1 || repeated["storage.unavailable"].ID != open["storage.unavailable"].ID {
		t.Fatal("a missing observation resolved or duplicated an alarm")
	}
	store(frame{120, reset, 10, 100, &low, "running", "available", &mediumUsage})
	active("host.cpu-high", "storage.capacity")
	store(frame{180, reset, 210, 700, &low, "running", "available", &lowUsage})
	active()
	history, _, err := service.ListAlerts(ctx, org, "", true)
	must(err)
	foreign, _, err := service.ListAlerts(ctx, other, "", true)
	must(err)
	if len(history) != 5 || len(foreign) != 0 {
		t.Fatalf("expected five resolved organization-scoped alarms, got %d and %d", len(history), len(foreign))
	}
	store(frame{240, reset, 250, 1300, &low, "crashed", "available", &lowUsage})
	active("vm.crashed")
	absent := agent.Snapshot{Capabilities: agent.Capabilities{QEMU: agent.Runtime{Available: true}},
		Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "fixture", Node: "fixture", Status: "online"}}}
	must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, base.Add(270*time.Second), absent) }))
	active()
}
