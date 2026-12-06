package inventory

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestMigrationNetworkSettings(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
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
	var owner auth.User
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Migration network lab') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text`,
		owner.OrganizationID, compute.NewID()+"@example.test").Scan(&owner.ID))
	key := make([]byte, 32)
	vault, err := secrets.New(key)
	must(err)
	service := New(db, vault, nil, time.Minute)
	token := base64.RawURLEncoding.EncodeToString(key)
	sourceAgent, destinationAgent := compute.NewID(), compute.NewID()
	endpoint := compute.LiveMigrationNetworkEndpoint{Address: netip.MustParseAddr("198.18.35.1"), Interface: "eth1.72", VLAN: 72, MTU: 1450}
	legacy := endpoint
	legacy.Address = netip.MustParseAddr("198.18.35.10")
	target := endpoint
	target.Address = netip.MustParseAddr("198.18.35.2")
	endpoints := map[string]compute.LiveMigrationNetworkEndpoint{sourceAgent: legacy, destinationAgent: target}
	service.ConfigureLiveMigration(cluster.LiveMigrationQuorumScope{}, cluster.OwnershipConnection{}, endpoints)
	register := func(agentID string, available compute.LiveMigrationNetworkEndpoint) string {
		t.Helper()
		handler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
			return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "migration-fixture", Version: "ci", Kernel: "6.12",
				Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "Network fixture", Node: "migration-fixture", Status: "online"}}}, nil
		}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
			MigrationEndpoints: func(context.Context) ([]compute.LiveMigrationNetworkEndpoint, error) {
				return []compute.LiveMigrationNetworkEndpoint{available}, nil
			},
		})
		must(err)
		node := httptest.NewTLSServer(handler)
		t.Cleanup(node.Close)
		host, err := service.Register(ctx, owner, RegisterInput{Name: "Migration host", Datacenter: "Lab", Endpoint: node.URL, Token: token,
			TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
		must(err)
		return host
	}
	source, destination := register(sourceAgent, endpoint), register(destinationAgent, target)
	initial, err := service.MigrationNetwork(ctx, owner.OrganizationID, source)
	must(err)
	if initial.Endpoint == nil || *initial.Endpoint != legacy || !initial.OptionsAvailable || !slices.Equal(initial.Options, []compute.LiveMigrationNetworkEndpoint{endpoint}) {
		t.Fatalf("legacy setting or observed choices were lost: %+v", initial)
	}
	if _, err := service.SetMigrationNetwork(ctx, owner, source, initial.Revision, &legacy); !errors.Is(err, ErrMigrationEndpointChanged) {
		t.Fatalf("accepted an address no longer observed on the source: %v", err)
	}
	revision, err := service.SetMigrationNetwork(ctx, owner, source, initial.Revision, &endpoint)
	must(err)
	if same, err := service.SetMigrationNetwork(ctx, owner, source, initial.Revision, &endpoint); err != nil || same != revision {
		t.Fatalf("could not replay the same save: %q, %v", same, err)
	}
	if _, err := service.SetMigrationNetwork(ctx, owner, source, initial.Revision, nil); !errors.Is(err, ErrMigrationNetworkChanged) {
		t.Fatalf("stale clear accepted: %v", err)
	}
	move := cluster.Handoff{Previous: cluster.Claim{Owner: cluster.NodeBoot{NodeID: sourceAgent}},
		Destination: cluster.NodeBoot{NodeID: destinationAgent}}
	// A fresh controller uses the persisted override and the other host's existing file setting.
	service = New(db, vault, nil, time.Minute)
	service.ConfigureLiveMigration(cluster.LiveMigrationQuorumScope{}, cluster.OwnershipConnection{}, endpoints)
	pair, err := service.liveMigrationNetwork(ctx, owner.OrganizationID, source, destination, move)
	must(err)
	if !pair.Valid() || pair.Source != endpoint || pair.Destination != target {
		t.Fatalf("save did not change the production migration plan: %+v", pair)
	}
	_, err = service.SetMigrationNetwork(ctx, owner, source, revision, nil)
	must(err)
	pair, err = service.liveMigrationNetwork(ctx, owner.OrganizationID, source, destination, move)
	must(err)
	if pair.Source != (compute.LiveMigrationNetworkEndpoint{}) || pair.Destination != target {
		t.Fatalf("removing the setting restored the legacy source: %+v", pair)
	}
	if _, err := service.MigrationNetwork(ctx, compute.NewID(), source); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read a setting from a different organization: %v", err)
	}
	var changes int
	must(db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE organization_id=$1 AND subject_id=$2 AND action='network.migration.configure'`,
		owner.OrganizationID, source).Scan(&changes))
	if changes != 2 {
		t.Fatalf("expected one recorded change for each save and clear, got %d", changes)
	}
}
