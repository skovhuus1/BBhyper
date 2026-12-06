package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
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
	server.jobs = jobs.New(db, nil, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
		RegisterVMOwner: func(context.Context, string, string, string, jobs.VMOwnershipRegistrationRequest) (cluster.Claim, error) {
			t.Error("an HTTP submission registered a VM inline")
			return cluster.Claim{}, jobs.ErrLiveMigrationUnavailable
		},
		LiveMigration: func(context.Context, string, string, string, jobs.LiveMigrationRequest) (jobs.LiveMigrationFlow, func(), error) {
			t.Error("an HTTP submission executed the worker inline")
			return jobs.LiveMigrationFlow{}, nil, jobs.ErrLiveMigrationUnavailable
		},
	})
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
			VALUES ($1,$2,$3,'Source','https://source.example.test','source','test','test','{"vmPower":true}','reachable',now(),now()) RETURNING id::text`,
			org, dc, compute.NewID())
		vm := compute.NewID()
		_, err := db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, host, vm,
			agent.Resource{Kind: "vm", ExternalID: vm, Status: "running", ConfigurationRevision: strings.Repeat("a", 64)})
		must(t, err)
		return org, host, vm
	}
	org, host, vm := fixture("Migration destination API")
	foreignOrg, foreign, foreignVM := fixture("Foreign migration destination API")
	updateCluster := id(t, `INSERT INTO host_clusters(organization_id,datacenter_id,name)
		SELECT organization_id,datacenter_id,'Local cluster' FROM host_connections WHERE id=$1 RETURNING id::text`, host)
	foreignCluster := id(t, `INSERT INTO host_clusters(organization_id,datacenter_id,name)
		SELECT $1,datacenter_id,'Foreign cluster' FROM host_connections WHERE id=$2 RETURNING id::text`, foreignOrg, foreign)
	_, err = db.Exec(ctx, "UPDATE host_connections SET cluster_id=$1 WHERE id=$2", updateCluster, host)
	must(t, err)
	for _, role := range []string{"super-admin", "cluster-admin", "network-admin", "storage-admin", "read-only"} {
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
			preflight := func(clusterID string, expected int) *httptest.ResponseRecorder {
				t.Helper()
				path := "/api/v1/updates/rolling-preflight?channel=stable&manifestId=" + strings.Repeat("a", 64) + "&clusterId=" + clusterID
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != expected {
					t.Fatalf("rolling update preflight = %d, want %d: %s", response.Code, expected, response.Body)
				}
				return response
			}
			if role == "super-admin" {
				preflight(foreignCluster, http.StatusNotFound)
				response := preflight(updateCluster, http.StatusOK)
				var report inventory.RollingUpdatePreflight
				must(t, json.Unmarshal(response.Body.Bytes(), &report))
				if report.Ready || len(report.Hosts) != 1 || report.Hosts[0].ID != host {
					t.Fatalf("rolling update preflight included an out-of-scope or unconfirmed host: %+v", report)
				}
			} else {
				preflight(updateCluster, http.StatusForbidden)
			}
			migrationSettings := func(method, hostID string, expected int) {
				t.Helper()
				request := httptest.NewRequest(method, "/api/v1/hosts/"+hostID+"/network/migration", nil)
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != expected {
					t.Fatalf("migration settings %s status = %d, want %d: %s", method, response.Code, expected, response.Body)
				}
			}
			if role == "super-admin" || role == "cluster-admin" || role == "network-admin" {
				migrationSettings(http.MethodGet, host, http.StatusOK)
				migrationSettings(http.MethodGet, foreign, http.StatusNotFound)
			} else {
				migrationSettings(http.MethodGet, host, http.StatusForbidden)
			}
			migrationSettings(http.MethodPut, host, http.StatusForbidden)
			placement := func(method, hostID string, csrf bool, expected int) {
				t.Helper()
				payload, err := json.Marshal(cluster.HostPlacementChange{ID: compute.NewID(), Paused: true})
				must(t, err)
				request := httptest.NewRequest(method, "/api/v1/hosts/"+hostID+"/placement", bytes.NewReader(payload))
				request.Header.Set("Content-Type", "application/json")
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				if csrf {
					request.Header.Set("X-CSRF-Token", authentication.CSRFToken(token))
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != expected {
					t.Fatalf("host placement %s status = %d, want %d: %s", method, response.Code, expected, response.Body)
				}
			}
			placement(http.MethodPut, host, false, http.StatusForbidden)
			evacuation := func(hostID string, expected int) {
				t.Helper()
				request := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+hostID+"/evacuation", nil)
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != expected {
					t.Fatalf("evacuation preview status = %d, want %d: %s", response.Code, expected, response.Body)
				}
			}
			if role == "super-admin" || role == "cluster-admin" {
				placement(http.MethodGet, host, false, http.StatusServiceUnavailable)
				placement(http.MethodPut, foreign, true, http.StatusNotFound)
				evacuation(foreign, http.StatusNotFound)
			} else {
				placement(http.MethodGet, host, false, http.StatusForbidden)
				placement(http.MethodPut, host, true, http.StatusForbidden)
				evacuation(host, http.StatusForbidden)
			}
			post := func(destination http.Handler, path string, input any, withCSRF bool, status int) *httptest.ResponseRecorder {
				t.Helper()
				payload, err := json.Marshal(input)
				must(t, err)
				request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
				request.Header.Set("Content-Type", "application/json")
				request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
				if withCSRF {
					request.Header.Set("X-CSRF-Token", authentication.CSRFToken(token))
				}
				response := httptest.NewRecorder()
				destination.ServeHTTP(response, request)
				if response.Code != status {
					t.Fatalf("%s status = %d, want %d: %s", path, response.Code, status, response.Body)
				}
				return response
			}
			rollingPath := "/api/v1/updates/rolling-jobs"
			rolling := jobs.RollingUpdateApproval{ID: compute.NewID(), Channel: "stable", ClusterID: updateCluster,
				ManifestID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)}
			post(handler, rollingPath, rolling, false, http.StatusForbidden)
			if role == "super-admin" {
				post(handler, rollingPath, rolling, true, http.StatusBadRequest)
				rolling.ApproveReboots = true
				post(handler, rollingPath, rolling, true, http.StatusConflict)
				rolling.ClusterID = foreignCluster
				post(handler, rollingPath, rolling, true, http.StatusNotFound)
			} else {
				post(handler, rollingPath, rolling, true, http.StatusForbidden)
			}
			approveEvacuation := jobs.HostEvacuationSubmission{ID: compute.NewID(), PreviewRevision: strings.Repeat("a", 64)}
			post(handler, "/api/v1/hosts/"+host+"/evacuation", approveEvacuation, false, http.StatusForbidden)
			if role == "super-admin" || role == "cluster-admin" {
				post(handler, "/api/v1/hosts/"+foreign+"/evacuation", approveEvacuation, true, http.StatusNotFound)
			} else {
				post(handler, "/api/v1/hosts/"+host+"/evacuation", approveEvacuation, true, http.StatusForbidden)
			}
			movePath := "/api/v1/vms/" + vm + "/migrate"
			input := jobs.LiveMigrationSubmission{ID: compute.NewID(), SourceHostID: host, DestinationHostID: foreign, ReviewRevision: strings.Repeat("d", 64)}
			ownershipPath := "/api/v1/hosts/" + host + "/vms/" + vm + "/ownership-registration"
			registration := map[string]string{"id": compute.NewID(), "revision": strings.Repeat("a", 64)}
			post(handler, ownershipPath, registration, false, http.StatusForbidden)
			if role != "super-admin" && role != "cluster-admin" {
				post(handler, ownershipPath, registration, true, http.StatusForbidden)
			} else {
				post(handler, "/api/v1/hosts/"+foreign+"/vms/"+foreignVM+"/ownership-registration", registration, true, http.StatusNotFound)
				post(handler, ownershipPath, registration, true, http.StatusConflict)
			}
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
				post(handler, movePath, input, true, http.StatusForbidden)
				post(handler, "/api/v1/jobs/"+input.ID+"/resume-live-migration", nil, true, http.StatusForbidden)
				post(handler, "/api/v1/jobs/"+input.ID+"/cancel-live-migration", nil, true, http.StatusForbidden)
				return
			}
			get(host, "invalid", "", http.StatusBadRequest)
			get(foreign, foreignVM, "", http.StatusNotFound)
			get(host, foreignVM, "", http.StatusNotFound)
			get(host, vm, foreign, http.StatusNotFound)
			get(host, vm, host, http.StatusBadRequest)
			post(handler, movePath, input, false, http.StatusForbidden)
			post(handler, movePath, input, true, http.StatusNotFound)
			valid := get(host, vm, "", http.StatusOK)
			var body inventory.LiveMigrationDestinationView
			if err := json.Unmarshal(valid.Body.Bytes(), &body); err != nil || body.SourceIssue != "quorum_unconfigured" ||
				body.Destinations == nil || len(body.Destinations) != 0 || valid.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("invalid unconfigured response: %s (%v)", valid.Body, err)
			}
			if role != "cluster-admin" {
				return
			}
			stoppedVM := compute.NewID()
			_, err = db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
				VALUES ($1,'vm',$2,$3,now())`, host, stoppedVM, agent.Resource{Kind: "vm", ExternalID: stoppedVM, Status: "stopped",
				ConfigurationRevision: registration["revision"], SystemDiskZFSPoolGUID: "1"})
			must(t, err)
			ownershipPath = "/api/v1/hosts/" + host + "/vms/" + stoppedVM + "/ownership-registration"
			firstRegistration := post(handler, ownershipPath, registration, true, http.StatusAccepted)
			replayRegistration := post(handler, ownershipPath, registration, true, http.StatusAccepted)
			wantJob := "/api/v1/jobs/" + registration["id"]
			if firstRegistration.Header().Get("Location") != wantJob || replayRegistration.Header().Get("Location") != wantJob {
				t.Fatal("the same registration did not return the same job")
			}
			post(handler, ownershipPath, map[string]string{"id": compute.NewID(), "revision": registration["revision"]}, true, http.StatusConflict)
			post(handler, wantJob+"/resume-ownership-registration", nil, true, http.StatusConflict)
			readRegistration := httptest.NewRequest(http.MethodGet, ownershipPath, nil)
			readRegistration.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
			registrationView := httptest.NewRecorder()
			handler.ServeHTTP(registrationView, readRegistration)
			var pending inventory.VMOwnershipRegistrationView
			if err := json.Unmarshal(registrationView.Body.Bytes(), &pending); err != nil || registrationView.Code != http.StatusOK ||
				pending.Status != "pending" || pending.JobID != registration["id"] {
				t.Fatalf("the queued registration was not available after reload: %s (%v)", registrationView.Body, err)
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
			// Use a checked plan in place of remote agents. The HTTP handler still
			// authorizes the request and enqueues and resumes a real PostgreSQL job.
			input.DestinationHostID = want[2].ID
			_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmPower":true}' WHERE id=$1`, host)
			must(t, err)
			sourceID := id(t, `SELECT agent_id::text FROM host_connections WHERE id=$1`, host)
			targetID := id(t, `SELECT agent_id::text FROM host_connections WHERE id=$1`, input.DestinationHostID)
			move := cluster.Handoff{ID: input.ID, LiveMigration: true,
				Previous: cluster.Claim{VM: cluster.VM{ClusterID: scope.ClusterID, ID: vm}, Generation: 1,
					Owner: cluster.NodeBoot{NodeID: sourceID, BootID: compute.NewID()}},
				Destination: cluster.NodeBoot{NodeID: targetID, BootID: compute.NewID()}}
			from, to := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
			plan := jobs.LiveMigrationRequest{Preparation: compute.LiveMigrationPreparation{Handoff: move, DefinitionRevision: strings.Repeat("a", 64)},
				SourceAddress: from, DestinationAddress: to,
				CPU: compute.LiveMigrationCPU{Machine: "pc-q35-10.0", Fingerprint: strings.Repeat("d", 64), TSCFrequency: 2_500_000_000},
				Network: compute.LiveMigrationNetwork{
					Source:      compute.LiveMigrationNetworkEndpoint{Address: from, Interface: "eth1.72", VLAN: 72, MTU: 1450},
					Destination: compute.LiveMigrationNetworkEndpoint{Address: to, Interface: "eth2.72", VLAN: 72, MTU: 1450},
				}}
			probes := 0
			checked := http.NewServeMux()
			checked.HandleFunc("POST /api/v1/vms/{vm}/migrate", func(w http.ResponseWriter, r *http.Request) {
				server.submitCheckedLiveMigration(w, r, func(_ context.Context, organization string, actual jobs.LiveMigrationSubmission) (jobs.LiveMigrationRequest, error) {
					probes++
					if organization != org || actual.VMID != vm || actual.SourceHostID != host || actual.DestinationHostID != input.DestinationHostID {
						t.Fatal("an unscoped migration reached the compatibility check")
					}
					return plan, nil
				})
			})
			post(checked, movePath, input, true, http.StatusConflict)
			var count int
			must(t, db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE id=$1`, input.ID).Scan(&count))
			if count != 0 {
				t.Fatal("a stale review created a migration job")
			}
			input.ReviewRevision = plan.ReviewRevision()
			accepted := post(checked, movePath, input, true, http.StatusAccepted)
			var queued jobs.Job
			must(t, json.Unmarshal(accepted.Body.Bytes(), &queued))
			if queued.ID != input.ID || queued.Kind != jobs.LiveMigrateVM || queued.Status != "queued" || queued.ActorID != account ||
				accepted.Header().Get("Location") != "/api/v1/jobs/"+input.ID {
				t.Fatalf("unexpected queued migration: %+v", queued)
			}
			_, err = db.Exec(ctx, `UPDATE host_resources SET observation_valid=false WHERE host_id=$1 AND external_id=$2`, host, vm)
			must(t, err)
			post(checked, movePath, input, true, http.StatusAccepted)
			changed := input
			changed.ReviewRevision = strings.Repeat("f", 64)
			post(checked, movePath, changed, true, http.StatusConflict)
			if probes != 2 {
				t.Fatalf("replay ran a new compatibility check: %d checks", probes)
			}
			resumePath := "/api/v1/jobs/" + input.ID + "/resume-live-migration"
			post(handler, resumePath, nil, true, http.StatusConflict)
			_, err = db.Exec(ctx, `UPDATE jobs SET status='recovery_required' WHERE id=$1`, input.ID)
			must(t, err)
			post(handler, resumePath, nil, true, http.StatusNoContent)
			if status := id(t, `SELECT status FROM jobs WHERE id=$1`, input.ID); status != "queued" {
				t.Fatalf("resuming the job did not requeue it: %s", status)
			}
			cancelPath := "/api/v1/jobs/" + input.ID + "/cancel-live-migration"
			post(handler, cancelPath, nil, false, http.StatusForbidden)
			receipt := post(handler, cancelPath, nil, true, http.StatusAccepted)
			var cancellation struct {
				ID string `json:"id"`
			}
			must(t, json.Unmarshal(receipt.Body.Bytes(), &cancellation))
			if cancellation.ID != input.ID || receipt.Header().Get("Location") != "/api/v1/jobs/"+input.ID {
				t.Fatalf("cancellation response did not identify the job: %s", receipt.Body)
			}
			post(handler, cancelPath, nil, true, http.StatusAccepted)
			if status := id(t, `SELECT status FROM jobs WHERE id=$1`, input.ID); status != "canceled" {
				t.Fatalf("unclaimed cancellation did not stop the job: %s", status)
			}
		})
	}
}
