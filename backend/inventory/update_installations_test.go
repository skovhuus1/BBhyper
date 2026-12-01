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
}
