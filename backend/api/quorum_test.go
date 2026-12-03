package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/features"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestQuorumOrganizationAccess(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_QUORUM_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, log))
	var organization, otherOrganization string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Quorum test') RETURNING id::text").Scan(&organization))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Foreign quorum test') RETURNING id::text").Scan(&otherOrganization))
	user := func(org, role string) (auth.User, string) {
		t.Helper()
		account := auth.User{OrganizationID: org, Email: compute.NewID() + "@example.test"}
		must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			org, account.Email).Scan(&account.ID))
		if role != "" {
			_, err := db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)", account.ID, role, org)
			must(err)
		}
		token := make([]byte, 32)
		_, err := rand.Read(token)
		must(err)
		digest := sha256.Sum256(token)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,$3)",
			digest[:], account.ID, time.Now().Add(time.Hour))
		must(err)
		return account, base64.RawURLEncoding.EncodeToString(token)
	}
	owner, ownerSession := user(organization, "read-only")
	otherOwner, otherSession := user(otherOrganization, "cluster-admin")
	_, restrictedSession := user(organization, "")
	_, administratorSession := user(organization, "cluster-admin")

	key := bytes.Repeat([]byte{27}, 32)
	token := base64.RawURLEncoding.EncodeToString(key)
	vault, err := secrets.New(key)
	must(err)
	authentication, err := auth.New(db, "", key, nil)
	must(err)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	must(err)
	identity := &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: private}
	controller, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	must(err)

	service := inventory.New(db, vault, identity, time.Minute)
	localAgent, legacyAgent, foreignAgent, clusterID := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	var lost atomic.Bool
	var blocked atomic.Bool
	var recoveries, dispatched atomic.Int32
	register := func(account auth.User, agentID, name string, observation func(context.Context, string) cluster.QuorumObservation) string {
		t.Helper()
		operations := agent.NativeOperations{QuorumObservation: observation}
		if agentID == localAgent {
			operations.QuorumMembership = func(_ context.Context, node string, request cluster.MembershipRequest, recovering bool) (cluster.MembershipReceipt, error) {
				if node != localAgent || request.ClusterID != clusterID {
					return cluster.MembershipReceipt{}, cluster.ErrHostMembershipDisabled
				}
				if recovering {
					recoveries.Add(1)
				} else {
					dispatched.Add(1)
				}
				if blocked.Load() {
					return cluster.MembershipReceipt{}, cluster.ErrMembershipPending
				}
				memberID := request.MemberID
				if request.Kind == cluster.AddLearner {
					memberID = "0000000000000004"
				}
				return cluster.MembershipReceipt{Action: request.MembershipAction, MemberID: memberID}, nil
			}
		}
		handler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
			return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "quorum-test", Version: "ci", Kernel: "6.12",
				Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: name, Node: "quorum-test", Status: "online"}}}, nil
		}, nil, nil, nil, nil, nil, nil, nil, operations)
		must(err)
		fixture := httptest.NewUnstartedServer(handler)
		fixture.TLS = controller.Clone()
		fixture.StartTLS()
		t.Cleanup(fixture.Close)
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fixture.Certificate().Raw})
		id, err := service.Register(ctx, account, inventory.RegisterInput{Name: name, Datacenter: "Lab", Endpoint: fixture.URL, Token: token, TLS: string(cert)})
		must(err)
		return id
	}
	local := register(owner, localAgent, "Quorumvært", func(context.Context, string) cluster.QuorumObservation {
		result := cluster.QuorumObservation{State: cluster.QuorumUnavailable, ObservedAt: time.Now().UTC(), ClusterID: clusterID}
		if lost.Load() {
			return result
		}
		result.State, result.LeaderID, result.Voters, result.VotesRequired = cluster.QuorumConfirmed, "0000000000000001", 2, 2
		result.Manageable = true
		result.Members = []cluster.QuorumObservedMember{
			{ID: result.LeaderID, Name: localAgent, ContactConfirmed: true},
			{ID: "0000000000000002", Name: foreignAgent},
			{ID: "0000000000000003", Name: "witness", Learner: true},
		}
		return result
	})
	legacy := register(owner, legacyAgent, "Ældre værtsagent", nil)
	register(otherOwner, foreignAgent, "Privat fremmed vært", nil)

	web := httptest.NewUnstartedServer(nil)
	origin := "http://" + web.Listener.Addr().String()
	queue := jobs.New(db, vault, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
		QuorumMembership: service.ChangeQuorumMembership,
	})
	worker, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		queue.Run(worker, log, jobs.ChangeQuorumMembership)
	}()
	defer func() { stopWorker(); <-workerDone }()
	api := New(log, db, nil, authentication, features.Registry{}, service, queue, nil, nil, nil, origin, false).Handler()
	dist := os.Getenv("BBHYPER_TEST_QUORUM_DIST")
	web.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dist == "" || strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/fixture/lose-quorum" {
			lost.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.FileServer(http.Dir(dist)).ServeHTTP(w, r)
	})
	web.Start()
	defer web.Close()
	read := func(session, id string, expected int) inventory.HostQuorum {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/hosts/"+id+"/quorum", nil)
		must(err)
		if session != "" {
			request.AddCookie(&http.Cookie{Name: "bbhyper-loopback-session", Value: session})
		}
		response, err := web.Client().Do(request)
		must(err)
		defer response.Body.Close()
		if response.StatusCode != expected {
			body, _ := io.ReadAll(response.Body)
			t.Fatalf("quorum response %d, want %d: %s", response.StatusCode, expected, body)
		}
		var result inventory.HostQuorum
		if expected == http.StatusOK {
			must(json.NewDecoder(response.Body).Decode(&result))
		}
		return result
	}
	observed := read(ownerSession, local, http.StatusOK)
	if !observed.Valid() || observed.State != cluster.QuorumConfirmed || len(observed.HostNames) != 1 ||
		observed.HostNames[observed.LeaderID] != "Quorumvært" {
		t.Fatalf("unexpected organization-scoped quorum: %+v", observed)
	}
	read(otherSession, local, http.StatusNotFound)
	read(restrictedSession, local, http.StatusForbidden)
	read("", local, http.StatusUnauthorized)
	read(ownerSession, legacy, http.StatusNotImplemented)

	post := func(session, path string, input any, includeCSRF bool, expectedStatus int) []byte {
		t.Helper()
		payload, err := json.Marshal(input)
		must(err)
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(payload))
		must(err)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", origin)
		if includeCSRF {
			request.Header.Set("X-CSRF-Token", authentication.CSRFToken(session))
		}
		request.AddCookie(&http.Cookie{Name: "bbhyper-loopback-session", Value: session})
		response, err := web.Client().Do(request)
		must(err)
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		must(err)
		if response.StatusCode != expectedStatus {
			t.Fatalf("POST %s = %d, want %d: %s", path, response.StatusCode, expectedStatus, data)
		}
		return data
	}
	jobID := compute.NewID()
	operation := cluster.MembershipRequest{ClusterID: clusterID,
		MembershipAction: cluster.MembershipAction{ID: jobID, Kind: cluster.RemoveMember, MemberID: "0000000000000003"}}
	confirmation := func(operation cluster.MembershipRequest) any {
		return struct {
			cluster.MembershipRequest
			Confirmed bool `json:"confirmed"`
		}{operation, true}
	}
	path := "/api/v1/hosts/" + local + "/quorum-membership"
	post(ownerSession, path, confirmation(operation), true, http.StatusForbidden)
	post(administratorSession, path, confirmation(operation), false, http.StatusForbidden)
	post(otherSession, path, confirmation(operation), true, http.StatusNotFound)
	post(administratorSession, path, operation, true, http.StatusBadRequest)
	blocked.Store(true)
	var submitted jobs.Job
	must(json.Unmarshal(post(administratorSession, path, confirmation(operation), true, http.StatusAccepted), &submitted))
	if submitted.ID != jobID {
		t.Fatalf("wrong queued operation: %+v", submitted)
	}
	post(administratorSession, path, confirmation(operation), true, http.StatusAccepted)
	conflict := operation
	conflict.MemberID = "0000000000000002"
	post(administratorSession, path, confirmation(conflict), true, http.StatusConflict)
	conflict.ID = compute.NewID()
	post(administratorSession, "/api/v1/hosts/"+legacy+"/quorum-membership", confirmation(conflict), true, http.StatusConflict)
	await := func(status string, attempts int) {
		t.Helper()
		until := time.Now().Add(9 * time.Second)
		for time.Now().Before(until) {
			var state string
			var count int
			must(db.QueryRow(ctx, "SELECT status,attempts FROM jobs WHERE id=$1", jobID).Scan(&state, &count))
			if state == status && count == attempts {
				return
			}
			time.Sleep(75 * time.Millisecond)
		}
		t.Fatalf("job did not reach %s after %d attempts", status, attempts)
	}
	await("retrying", 1)
	var delayed bool
	must(db.QueryRow(ctx, "SELECT available_at>now()+interval '40 seconds' FROM jobs WHERE id=$1", jobID).Scan(&delayed))
	if !delayed {
		t.Fatal("automatic recovery did not allow the previous Raft lock to expire")
	}
	for attempt := 2; attempt <= 3; attempt++ {
		_, err := db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1 AND status='retrying'", jobID)
		must(err)
		if attempt == 2 {
			await("retrying", attempt)
		} else {
			await("recovery_required", attempt)
		}
	}
	if dispatched.Load() != 1 || recoveries.Load() != 2 {
		t.Fatalf("unexpected native dispatches: %d attempts and %d recoveries", dispatched.Load(), recoveries.Load())
	}
	post(administratorSession, path, confirmation(conflict), true, http.StatusConflict)
	resumePath := "/api/v1/jobs/" + jobID + "/resume-quorum-membership"
	post(administratorSession, resumePath, map[string]bool{"confirmed": false}, true, http.StatusBadRequest)
	post(ownerSession, resumePath, map[string]bool{"confirmed": true}, true, http.StatusForbidden)
	post(otherSession, resumePath, map[string]bool{"confirmed": true}, true, http.StatusNotFound)
	blocked.Store(false)
	post(administratorSession, resumePath, map[string]bool{"confirmed": true}, true, http.StatusNoContent)
	await("completed", 1)
	var result agent.QuorumMembershipResult
	must(db.QueryRow(ctx, "SELECT result FROM jobs WHERE id=$1", jobID).Scan(&result))
	if !result.ValidFor(operation) || dispatched.Load() != 2 || recoveries.Load() != 2 {
		t.Fatalf("unexpected confirmed receipt %+v after %d dispatches and %d recoveries", result, dispatched.Load(), recoveries.Load())
	}

	if script := os.Getenv("BBHYPER_TEST_QUORUM_BROWSER"); script != "" {
		browser := exec.CommandContext(ctx, "node", script)
		browser.Env = append(os.Environ(), "BBHYPER_TEST_QUORUM_ORIGIN="+origin,
			"BBHYPER_TEST_QUORUM_SESSION="+ownerSession, "BBHYPER_TEST_QUORUM_HOST="+local,
			"BBHYPER_TEST_QUORUM_LEGACY="+legacy, "BBHYPER_TEST_QUORUM_ADMIN_SESSION="+administratorSession)
		browser.Stdout, browser.Stderr = os.Stdout, os.Stderr
		must(browser.Run())
	}
}
