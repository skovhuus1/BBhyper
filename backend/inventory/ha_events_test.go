package inventory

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
	"virtualization-platform/backend/notifications"
	"virtualization-platform/cluster-engine"
	compute "virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestInventoryHAFailoverEvents(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_RESOURCE_ALERTS_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	check(err)
	defer db.Close()
	check(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		check(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('HA event fixtures') RETURNING id::text")
	foreign := id("INSERT INTO organizations (name) VALUES ('Other HA event fixtures') RETURNING id::text")
	site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'HA site') RETURNING id::text", org)
	operator := id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
		org, compute.NewID()+"@example.org")
	_, err = db.Exec(ctx, "INSERT INTO notification_channels (organization_id,kind,name,settings) VALUES ($1,'webhook','Fixture channel',$2)", org, []byte{1})
	check(err)
	addHost := func(node, name, endpoint string) string {
		t.Helper()
		return id(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
			hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,$3,$4,$5,$4,'1','6.12','{}','reachable',now(),now()) RETURNING id::text`,
			org, site, node, name, endpoint)
	}
	source := cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()}
	destination := cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()}
	addHost(source.NodeID, "Source host", "https://source.example.org")
	host := addHost(destination.NodeID, "Destination host", "https://destination.example.org")
	vm := cluster.VM{ClusterID: compute.NewID(), ID: compute.NewID()}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	event := cluster.HAFailoverEvent{Handoff: cluster.Handoff{ID: compute.NewID(),
		Previous: cluster.Claim{VM: vm, Owner: source, Generation: 1}, Destination: destination,
		HAApproval: compute.NewID(), HAPlacement: true, HAAutomatic: true}, ConfirmedAt: at}
	page := cluster.HAEventPage{
		Next:    cluster.HAEventCursor{ClusterID: vm.ClusterID, QuorumID: "1234567890abcdef", Revision: 8},
		Entries: []cluster.HAEventEntry{{Revision: 8, Event: event}},
	}
	apply := func(frame cluster.HAEventPage) error {
		snap := agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: destination.NodeID,
			Hostname: "destination", Version: "1", Kernel: "6.12", HAFailovers: &frame,
			Capabilities: agent.Capabilities{QEMU: agent.Runtime{Available: true}},
			Resources: []agent.Resource{
				{Kind: "host", ExternalID: destination.NodeID, Name: "Destination host", Node: "destination", Status: "online"},
				{Kind: "vm", ExternalID: vm.ID, Name: "Recovered VM", Node: "destination", Status: "running"},
			},
		}
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, time.Now(), snap) })
	}
	check(apply(page))
	check(apply(page))
	var latest cluster.HAEventCursor
	check(db.QueryRow(ctx, "SELECT ha_event_cursor FROM host_connections WHERE id=$1", host).Scan(&latest))
	if latest != page.Next {
		t.Fatalf("unexpected persisted cursor: %+v", latest)
	}
	eventID := id(`SELECT id::text FROM ha_failover_events WHERE organization_id=$1 AND vm_id=$2 AND generation=2
		AND source_agent_id=$3 AND destination_agent_id=$4 AND confirmed_at=$5 AND automatic`,
		org, vm.ID, source.NodeID, destination.NodeID, at)
	alarms := notifications.New(db, nil, "")
	active, _, err := alarms.ListAlerts(ctx, org, "", false)
	check(err)
	if len(active) != 1 || active[0].Kind != "ha.failover.completed" || active[0].SubjectID != eventID ||
		active[0].HostID != host || active[0].Source != "Recovered VM · Source host → Destination host" ||
		!active[0].FirstSeen.Equal(at) || !active[0].LastSeen.Equal(at) || active[0].Observations != 1 || active[0].Pending != 1 {
		t.Fatalf("expected one dated HA event with one queued delivery: %+v", active)
	}
	check(alarms.Acknowledge(ctx, auth.User{OrganizationID: org, ID: operator}, active[0].ID))
	check(apply(page))
	history, _, err := alarms.ListAlerts(ctx, org, "", true)
	check(err)
	if len(history) != 1 || history[0].ID != active[0].ID || history[0].AcknowledgedAt == nil || history[0].Pending != 1 {
		t.Fatalf("the acknowledged HA event did not move to history: %+v", history)
	}
	other, _, err := alarms.ListAlerts(ctx, foreign, "", true)
	check(err)
	if len(other) != 0 {
		t.Fatalf("foreign organization received HA events: %+v", other)
	}
	foreignEvent := event
	foreignEvent.Handoff.Destination.NodeID = compute.NewID()
	page.Next.Revision++
	page.Entries = []cluster.HAEventEntry{{Revision: page.Next.Revision, Event: foreignEvent}}
	if err := apply(page); !errors.Is(err, agent.ErrProtocol) {
		t.Fatalf("another destination's event was accepted: %v", err)
	}
	var cursor cluster.HAEventCursor
	check(db.QueryRow(ctx, "SELECT ha_event_cursor FROM host_connections WHERE id=$1", host).Scan(&cursor))
	if cursor != latest {
		t.Fatalf("an invalid page advanced the cursor: %+v", cursor)
	}
	event.Handoff.ID = compute.NewID()
	event.GuestCheck = &cluster.HAGuestCheck{State: cluster.HAGuestTimedOut, CheckedAt: at.Add(2 * time.Minute)}
	page.Entries[0].Event = event
	check(apply(page))
	check(apply(page))
	check(db.QueryRow(ctx, "SELECT ha_event_cursor FROM host_connections WHERE id=$1", host).Scan(&cursor))
	if cursor != page.Next {
		t.Fatalf("the next confirmed event did not advance the cursor: %+v", cursor)
	}
	active, _, err = alarms.ListAlerts(ctx, org, "", false)
	check(err)
	if len(active) != 1 || active[0].SubjectID == eventID || active[0].Kind != "ha.failover.guest-timeout" ||
		active[0].Severity != "warning" || !active[0].FirstSeen.Equal(at) || !active[0].LastSeen.Equal(event.GuestCheck.CheckedAt) ||
		active[0].Observations != 1 || active[0].Pending != 1 {
		t.Fatalf("expected one dated guest health warning and delivery: %+v", active)
	}
	var persisted cluster.HAGuestCheck
	check(db.QueryRow(ctx, "SELECT guest_check,guest_checked_at FROM ha_failover_events WHERE id=$1", active[0].SubjectID).
		Scan(&persisted.State, &persisted.CheckedAt))
	if persisted.State != event.GuestCheck.State || !persisted.CheckedAt.Equal(event.GuestCheck.CheckedAt) {
		t.Fatalf("did not preserve the guest check evidence: %+v", persisted)
	}
}
