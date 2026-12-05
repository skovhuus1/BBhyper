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
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/features"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/backend/nodepreflight/bmcinstall"
	"virtualization-platform/backend/secrets"
	compute "virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestManagedJoinPinsAndConsumesApproval(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_BMC_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(migrations.Apply(ctx, db, log))
	master := bytes.Repeat([]byte{49}, 32)
	authenticator, err := auth.New(db, "", master, nil)
	must(err)
	vault, err := secrets.New(master)
	must(err)
	org := func() string {
		var id string
		must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Managed join test') RETURNING id::text").Scan(&id))
		return id
	}
	owner, other := org(), org()
	account := func(organization, role string) (string, string) {
		var id string
		must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
			organization, compute.NewID()+"@example.test").Scan(&id))
		_, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
			VALUES ($1,$2,'organization',$3)`, id, role, organization)
		must(err)
		session := make([]byte, 32)
		_, err = rand.Read(session)
		must(err)
		sum := sha256.Sum256(session)
		_, err = db.Exec(ctx, `INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,now()+interval '1 hour')`, sum[:], id)
		must(err)
		return id, base64.RawURLEncoding.EncodeToString(session)
	}
	actor, admin := account(owner, "super-admin")
	_, restricted := account(owner, "datacenter-admin")
	_, foreign := account(other, "super-admin")
	datacenter := func(organization string) string {
		var id string
		must(db.QueryRow(ctx, `INSERT INTO datacenters (organization_id,name) VALUES ($1,'Managed DC') RETURNING id::text`, organization).Scan(&id))
		return id
	}
	dc, foreignDC := datacenter(owner), datacenter(other)
	var cluster string
	must(db.QueryRow(ctx, `INSERT INTO host_clusters (organization_id,datacenter_id,name)
		VALUES ($1,$2,'Managed cluster') RETURNING id::text`, owner, dc).Scan(&cluster))
	uuid, agentID, launchID := compute.NewID(), compute.NewID(), compute.NewID()
	const version = "0.1.0-dev.127"
	_, err = db.Exec(ctx, `INSERT INTO bmc_installer_launches
		(id,organization_id,actor_id,origin,system_path,system_uuid,slot_path,certificate_hash,manifest_id,version,status,power_requested_at)
		VALUES ($1,$2,$3,'https://bmc.example.test','/redfish/v1/Systems/Node',$4,'/redfish/v1/Systems/Node/VirtualMedia/Drive',
		'recorded',$5,$6,'started',now())`, launchID, owner, actor, uuid, strings.Repeat("c", 64), version)
	must(err)

	pub, clientKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	clientCert := &x509.Certificate{SerialNumber: big.NewInt(8), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, clientCert, clientCert, pub, clientKey)
	must(err)
	identity := &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: clientKey}
	controller, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	must(err)
	inv := inventory.New(db, vault, identity, time.Hour)
	bmc := bmcinstall.New(db, vault, nil)
	var handler http.Handler
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	defer server.Close()
	handler = New(log, db, nil, authenticator, features.Registry{}, inv, nil, nil, nil, nil, server.URL, true, bmc).Handler()
	certPath := filepath.Join(t.TempDir(), "management.crt")
	must(os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600))
	t.Setenv("BBHYPER_NODE_JOIN_WEB_CERT_FILE", certPath)

	interfaces, err := net.InterfaceAddrs()
	must(err)
	var address string
	for _, connection := range interfaces {
		if ip, ok := connection.(*net.IPNet); ok && ip.IP.To4() != nil && ip.IP.IsPrivate() {
			address = ip.IP.String()
			break
		}
	}
	if address == "" {
		t.Fatal("provide a private IPv4 address for the managed host fixture")
	}
	target := inventory.ManagedJoinTarget{Name: "Test installed host", Address: address, DatacenterID: dc, ClusterID: cluster}
	call := func(method, path, session string, csrf bool, input any, expected int, output any) {
		t.Helper()
		body, err := json.Marshal(input)
		must(err)
		r := httptest.NewRequest(method, server.URL+path, bytes.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", server.URL)
		r.AddCookie(&http.Cookie{Name: "__Host-bbhyper-session", Value: session})
		if csrf {
			r.Header.Set("X-CSRF-Token", authenticator.CSRFToken(session))
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		if out.Code != expected {
			t.Fatalf("%s %s returned %d instead of %d: %s", method, path, out.Code, expected, out.Body.String())
		}
		if output != nil {
			must(json.NewDecoder(out.Body).Decode(output))
		}
	}
	launchPath := "/api/v1/nodes/bmc/launches/" + launchID + "/profile"
	const placementsPath = "/api/v1/nodes/bmc/placements"
	call("GET", placementsPath, restricted, false, nil, 403, nil)
	call("POST", launchPath, foreign, true, target, 403, nil)
	call("POST", launchPath, admin, false, target, 403, nil)
	var placements []inventory.ManagedJoinPlacement
	call("GET", placementsPath, admin, false, nil, 200, &placements)
	if len(placements) != 1 || placements[0].ClusterID != cluster {
		t.Fatalf("unscoped or missing placements: %+v", placements)
	}
	disallowed := target
	disallowed.DatacenterID = foreignDC
	call("POST", launchPath, admin, true, disallowed, 409, nil)
	var first, profile nodejoin.Profile
	call("POST", launchPath, admin, true, target, 201, &first)
	call("POST", launchPath, admin, true, target, 201, &profile)
	if first.Secret == profile.Secret || profile.SystemUUID != uuid || profile.Version != version || profile.NodeAddress != address {
		t.Fatal("management failed to bind the new profile to the installer and address")
	}
	node, err := nodejoin.PrepareListener(t.TempDir(), profile)
	must(err)
	claim := nodejoin.Claim{AgentID: agentID, Token: node.Token,
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate.Certificate[0]}))}
	var mismatched atomic.Bool
	var probes atomic.Int32
	agentServer := &http.Server{TLSConfig: controller, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.VerifiedChains) == 0 || r.Header.Get("Authorization") != "Bearer "+node.Token || r.URL.Path != "/v1/inventory" {
			http.Error(w, "unverified identity", http.StatusUnauthorized)
			return
		}
		probes.Add(1)
		system, release := uuid, version
		if mismatched.Load() {
			release = "0.1.0-dev.126"
		}
		_ = json.NewEncoder(w).Encode(agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, SystemUUID: system,
			Hostname: "installed-node", Version: release, Kernel: "6.12.1",
			Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "installed-node", Node: "installed-node", Status: "online"}}})
	})}
	controller.Certificates = []tls.Certificate{node.Certificate}
	socket, err := net.Listen("tcp4", node.Bind)
	must(err)
	defer socket.Close()
	go agentServer.ServeTLS(socket, "", "")
	defer agentServer.Close()
	if _, err := nodejoin.Enroll(ctx, first, claim); !errors.Is(err, nodejoin.ErrDenied) || probes.Load() != 0 {
		t.Fatal("an earlier profile reached the agent")
	}
	mismatched.Store(true)
	if _, err := nodejoin.Enroll(ctx, profile, claim); err == nil || probes.Load() != 1 {
		t.Fatal("the unexpected installed version was registered")
	}
	mismatched.Store(false)
	receipt, err := nodejoin.Enroll(ctx, profile, claim)
	must(err)
	inv = inventory.New(db, vault, identity, time.Hour)
	handler = New(log, db, nil, authenticator, features.Registry{}, inv, nil, nil, nil, nil, server.URL, true, bmc).Handler()
	again, err := nodejoin.Enroll(ctx, profile, claim)
	must(err)
	if again != receipt || receipt.HostID == "" || probes.Load() != 2 {
		t.Fatal("lost response replay returned a different host or probed again")
	}
	otherClaim := claim
	otherClaim.AgentID = compute.NewID()
	if _, err := nodejoin.Enroll(ctx, profile, otherClaim); !errors.Is(err, nodejoin.ErrDenied) {
		t.Fatal("the consumed profile accepted another agent")
	}
	var persistedGrant []byte
	var host, setCluster, name string
	must(db.QueryRow(ctx, `SELECT h.id::text,h.cluster_id::text,h.name,j.grant_digest
		FROM host_connections h JOIN managed_node_joins j ON j.host_id=h.id WHERE j.launch_id=$1`, launchID).
		Scan(&host, &setCluster, &name, &persistedGrant))
	if host != receipt.HostID || setCluster != cluster || name != target.Name || persistedGrant != nil {
		t.Fatal("registration did not preserve the agreed placement or clear the grant")
	}
	var summary struct{ Joins []inventory.ManagedJoinStatus }
	call("GET", "/api/v1/nodes/bmc/launches", admin, false, nil, 200, &summary)
	if len(summary.Joins) != 1 || summary.Joins[0].HostStatus != "reachable" {
		t.Fatalf("live inventory status missing: %+v", summary)
	}
	call("POST", launchPath, admin, true, target, 409, nil)
}
