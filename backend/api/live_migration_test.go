package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestLiveMigrationDestinationsAccess(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	must(t, err)
	defer db.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(t, migrations.Apply(ctx, db, log))
	authentication, err := auth.New(db, "", make([]byte, 32), nil)
	must(t, err)
	server := &Server{db: db, auth: authentication, log: log, inventory: inventory.New(db, nil, nil, time.Minute)}
	handler := server.Handler()
	id := func(t *testing.T, query string, args ...any) string {
		t.Helper()
		var result string
		must(t, db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	fixture := func(name string) (string, string, string) {
		t.Helper()
		org := id(t, "INSERT INTO organizations (name) VALUES ($1) RETURNING id::text", name)
		dc := id(t, "INSERT INTO datacenters (organization_id,name) VALUES ($1,'Lab') RETURNING id::text", org)
		host := id(t, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,
			capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,$3,'Source','https://source.example.test','source','test','test','{}','reachable',now(),now()) RETURNING id::text`,
			org, dc, compute.NewID())
		vm := compute.NewID()
		_, err := db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, host, vm,
			agent.Resource{Kind: "vm", ExternalID: vm, Status: "running", ConfigurationRevision: strings.Repeat("a", 64)})
		must(t, err)
		return org, host, vm
	}
	org, host, vm := fixture("Migration destination API")
	_, foreign, foreignVM := fixture("Foreign migration destination API")
	for _, role := range []string{"super-admin", "cluster-admin", "storage-admin", "read-only"} {
		t.Run(role, func(t *testing.T) {
			account := id(t, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
				org, compute.NewID()+"@example.test")
			_, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
				VALUES ($1,$2,'organization',$3)`, account, role, org)
			must(t, err)
			raw := make([]byte, 32)
			_, err = rand.Read(raw)
			must(t, err)
			digest := sha256.Sum256(raw)
			_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,now()+interval '1 hour')", digest[:], account)
			must(t, err)
			token := base64.RawURLEncoding.EncodeToString(raw)
			get := func(host, vm, target string, status int) *httptest.ResponseRecorder {
				t.Helper()
				path := "/api/v1/hosts/" + host + "/vms/" + vm + "/live-migration-destinations"
				if target != "" {
					path += "/" + target
				}
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != status {
					t.Fatalf("status = %d, want %d: %s", response.Code, status, response.Body)
				}
				return response
			}
			if role != "super-admin" && role != "cluster-admin" {
				get(host, vm, "", http.StatusForbidden)
				get(host, vm, foreign, http.StatusForbidden)
				return
			}
			get(host, "invalid", "", http.StatusBadRequest)
			get(foreign, foreignVM, "", http.StatusNotFound)
			get(host, foreignVM, "", http.StatusNotFound)
			get(host, vm, foreign, http.StatusNotFound)
			get(host, vm, host, http.StatusBadRequest)
			valid := get(host, vm, "", http.StatusOK)
			var body inventory.LiveMigrationDestinationView
			if err := json.Unmarshal(valid.Body.Bytes(), &body); err != nil || body.SourceIssue != "quorum_unconfigured" ||
				body.Destinations == nil || len(body.Destinations) != 0 || valid.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("invalid unconfigured response: %s (%v)", valid.Body, err)
			}
			if role != "cluster-admin" {
				return
			}
			want := []inventory.LiveMigrationDestination{
				{Name: "Disconnected", Status: "host_unreachable"},
				{Name: "Missing KVM", Status: "compute_unavailable"},
				{Name: "Quorum candidate", Status: "host_boot_unconfirmed"},
			}
			for i := range want {
				candidate := &want[i]
				reachability := "reachable"
				if candidate.Status == "host_unreachable" {
					reachability = "unreachable"
				}
				capable := candidate.Status == "host_boot_unconfirmed"
				capabilities := agent.Capabilities{VMCreate: capable, KVMDevice: capable, QEMU: agent.Runtime{Available: capable}}
				agentID := compute.NewID()
				candidate.ID = id(t, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,
					version,kernel,capabilities,status,last_attempt,last_contact)
					SELECT organization_id,datacenter_id,$2,$3,$4,hostname,version,kernel,$5,$6,now(),now()
					FROM host_connections WHERE id=$1 RETURNING id::text`, host, agentID, candidate.Name,
					"https://"+agentID+".example.test", capabilities, reachability)
			}
			scope := cluster.LiveMigrationQuorumScope{ClusterID: compute.NewID()}
			server.inventory.ConfigureLiveMigration(scope, cluster.OwnershipConnection{}, nil)
			unavailable := get(host, vm, "", http.StatusOK)
			if err := json.Unmarshal(unavailable.Body.Bytes(), &body); err != nil ||
				body.SourceIssue != "quorum_unavailable" || len(body.Destinations) != len(want) {
				t.Fatalf("invalid quorum outage response: %s (%v)", unavailable.Body, err)
			}
			for i, candidate := range body.Destinations {
				if candidate != want[i] {
					t.Fatalf("destination %d = %+v, want %+v", i, candidate, want[i])
				}
			}
			destination := get(host, vm, want[2].ID, http.StatusOK)
			var check inventory.LiveMigrationDestination
			if err := json.Unmarshal(destination.Body.Bytes(), &check); err != nil ||
				check.ID != want[2].ID || check.Name != want[2].Name || check.Status != "quorum_unavailable" {
				t.Fatalf("invalid selected destination response: %s (%v)", destination.Body, err)
			}
		})
	}
}
