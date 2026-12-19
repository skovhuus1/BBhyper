package inventory

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/network-engine"
)

func TestDatacenterInventoryAcrossRegistrations(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_ISO_DB")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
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
	key := []byte(strings.Repeat("x", 32))
	token := base64.RawURLEncoding.EncodeToString(key)
	vault, err := secrets.New(key)
	must(err)
	service := New(db, vault, nil, time.Hour)
	owner := func() auth.User {
		var user auth.User
		must(db.QueryRow(ctx, `INSERT INTO organizations(name) VALUES ($1) RETURNING id::text`, compute.NewID()).Scan(&user.OrganizationID))
		must(db.QueryRow(ctx, `INSERT INTO users(organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
			user.OrganizationID, compute.NewID()+"@example.test").Scan(&user.ID))
		return user
	}
	register := func(user auth.User, site string) string {
		id := compute.NewID()
		runtime := agent.Runtime{Available: true}
		handler, err := agent.Handler(token, id, func(context.Context) (agent.Snapshot, error) {
			return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: id, Hostname: "node", Version: "ci", Kernel: "6.12",
				Capabilities: agent.Capabilities{QEMU: runtime, LXC: runtime, Storage: runtime, VMCreate: true,
					PortGroups: []network.PortGroup{{VLAN: 10, Name: "LAN-" + site}}},
				Resources: []agent.Resource{
					{Kind: "host", ExternalID: id, Node: "node", Name: "Host", Status: "online"},
					{Kind: "vm", ExternalID: compute.NewID(), Node: "node", Name: "Guest", Status: "stopped"},
					{Kind: "container", ExternalID: "app", Node: "node", Name: "App", Status: "running"},
					{Kind: "storage", ExternalID: compute.NewID(), Node: "node", Name: "Data", Status: "available"},
				}}, nil
		}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{})
		must(err)
		node := httptest.NewTLSServer(handler)
		t.Cleanup(node.Close)
		host, err := service.Register(ctx, user, RegisterInput{Name: "Node-" + site, Datacenter: site, Cluster: "Production", Endpoint: node.URL, Token: token,
			TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
		must(err)
		return host
	}
	user, other := owner(), owner()
	east, west := register(user, "East"), register(user, "West")
	foreign := register(other, "East")
	_, err = db.Exec(ctx, `UPDATE host_connections SET boot_update='{}',boot_update_seen_at=now() WHERE id IN ($1,$2)`, east, foreign)
	must(err)
	boot, err := service.HostBootUpdates(ctx, user.OrganizationID)
	must(err)
	if len(boot) != 1 || boot[0].HostID != east || len(boot[0].Guests) != 0 || len(boot[0].BlockedGuests) != 1 || boot[0].BlockedGuests[0] != "LXC · App" {
		t.Fatalf("wrong guest blockers or organization scope: %+v", boot)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET boot_update=NULL,boot_update_seen_at=NULL WHERE id IN ($1,$2)`, east, foreign)
	must(err)
	restarted := New(db, vault, nil, time.Hour)
	inventory, err := restarted.List(ctx, user.OrganizationID)
	must(err)
	if len(inventory.Hosts) != 2 || len(inventory.Resources) != 8 {
		t.Fatal("wrong inventory size")
	}
	a, b := inventory.Hosts[0], inventory.Hosts[1]
	if a.ID != east || b.ID != west || a.DatacenterID == b.DatacenterID || a.ClusterID == nil || b.ClusterID == nil || *a.ClusterID == *b.ClusterID {
		t.Fatal("identically named clusters were mixed across sites")
	}
	for _, host := range inventory.Hosts {
		groups := host.Capabilities.PortGroups
		if len(groups) != 1 || groups[0].Name != "LAN-"+host.Datacenter || groups[0].VLAN != 10 {
			t.Fatal("wrong network")
		}
		counts := map[string]int{}
		for _, r := range inventory.Resources {
			if r.HostID == host.ID {
				counts[r.Kind]++
			}
		}
		for _, kind := range []string{"host", "vm", "container", "storage"} {
			if counts[kind] != 1 {
				t.Fatalf("missing or duplicate %s", kind)
			}
		}
	}
	isolated, err := restarted.List(ctx, other.OrganizationID)
	must(err)
	if len(isolated.Hosts) != 1 || isolated.Hosts[0].ID != foreign || len(isolated.Resources) != 4 {
		t.Fatal("organization scope lost")
	}
	for _, r := range isolated.Resources {
		if r.HostID != foreign {
			t.Fatal("foreign resource")
		}
	}
}
