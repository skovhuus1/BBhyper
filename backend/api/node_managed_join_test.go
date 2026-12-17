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

	"github.com/google/go-tpm/tpm2/transport"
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
	t.Run("BMC", func(t *testing.T) { testManagedJoin(t, false, nil, nil) })
	t.Run("PXE", func(t *testing.T) { testManagedJoin(t, true, nil, nil) })
}

func testManagedJoin(t *testing.T, pxe bool, tpm, otherTPM transport.TPM) {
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
	version := "0.1.0-dev.127"
	if tpm != nil {
		version = "0.1.0-dev.130"
	}
	if !pxe {
		_, err = db.Exec(ctx, `INSERT INTO bmc_installer_launches
			(id,organization_id,actor_id,origin,system_path,system_uuid,slot_path,certificate_hash,manifest_id,version,status,power_requested_at)
			VALUES ($1,$2,$3,'https://bmc.example.test','/redfish/v1/Systems/Node',$4,'/redfish/v1/Systems/Node/VirtualMedia/Drive',
			'recorded',$5,$6,'started',now())`, launchID, owner, actor, uuid, strings.Repeat("c", 64), version)
		must(err)
	}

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
	var bmc *bmcinstall.Service
	if !pxe {
		bmc = bmcinstall.New(db, vault, nil, inv)
	}
	var handler http.Handler
	var deliveryRequests atomic.Int32
	var lastTPMEnvelope atomic.Pointer[[]byte]
	var replayTPMEnvelope atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == nodejoin.PairingPath {
			deliveryRequests.Add(1)
		}
		if r.URL.Path == nodejoin.PXETPMPath {
			deliveryRequests.Add(1)
			if replayTPMEnvelope.Load() {
				_, _ = w.Write(*lastTPMEnvelope.Load())
				return
			}
			result := httptest.NewRecorder()
			handler.ServeHTTP(result, r)
			if result.Code == http.StatusOK {
				body := result.Body.Bytes()
				lastTPMEnvelope.Store(&body)
			}
			w.WriteHeader(result.Code)
			_, _ = w.Write(result.Body.Bytes())
			return
		}
		handler.ServeHTTP(w, r)
	}))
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
	basePath := "/api/v1/nodes/bmc/launches/" + launchID
	placementsPath := "/api/v1/nodes/bmc/placements"
	pairingTarget := nodejoin.PairingTarget{SystemUUID: uuid, Version: version}
	var codeBody any = target
	if pxe {
		basePath = "/api/v1/nodes/pxe/registrations/" + launchID
		placementsPath = "/api/v1/nodes/pxe/placements"
		codeBody = struct {
			inventory.ManagedJoinTarget
			nodejoin.PairingTarget
			Confirmed bool `json:"confirmed"`
		}{target, pairingTarget, true}
	}
	launchPath, codePath := basePath+"/profile", basePath+"/pairing-code"
	manualCodeBody := codeBody
	var fingerprint string
	if tpm != nil {
		fingerprint, err = nodejoin.PXETPMFingerprint(tpm)
		must(err)
		codePath = basePath + "/tpm"
		codeBody = map[string]any{
			"name": target.Name, "address": target.Address, "datacenterId": dc, "clusterId": cluster,
			"systemUuid": uuid, "version": version, "tpmFingerprint": fingerprint, "confirmed": true,
		}
	}
	call("GET", placementsPath, restricted, false, nil, 403, nil)
	call("POST", codePath, restricted, true, codeBody, 403, nil)
	call("POST", codePath, admin, false, codeBody, 403, nil)
	var placements []inventory.ManagedJoinPlacement
	call("GET", placementsPath, admin, false, nil, 200, &placements)
	if len(placements) != 1 || placements[0].ClusterID != cluster {
		t.Fatalf("unscoped or missing placements: %+v", placements)
	}
	var first, profile nodejoin.Profile
	if !pxe {
		call("POST", launchPath, foreign, true, target, 403, nil)
		call("POST", launchPath, admin, false, target, 403, nil)
		disallowed := target
		disallowed.DatacenterID = foreignDC
		call("POST", launchPath, admin, true, disallowed, 409, nil)
		call("POST", launchPath, admin, true, target, 201, &first)
	}
	var published struct{ Code, BootValue string }
	call("POST", codePath, admin, true, codeBody, 201, &published)
	call("POST", codePath, foreign, true, codeBody, 403, nil)
	fetchProfile := func(ctx context.Context) ([]byte, error) {
		if tpm != nil {
			return nodejoin.FetchTPMPairedProfile(ctx, tpm, published.BootValue, pairingTarget)
		}
		return nodejoin.FetchPairedProfile(ctx, published.Code, pairingTarget)
	}
	if pxe {
		previous, err := fetchProfile(ctx)
		must(err)
		first, err = nodejoin.DecodeProfile(bytes.NewReader(previous))
		clear(previous)
		must(err)
	}
	oldCode := published.Code
	call("POST", codePath, admin, true, codeBody, 201, &published)
	if tpm == nil {
		if oldCode == published.Code {
			t.Fatal("management reused the old retrieval credential")
		}
		wrongPin := published.Code[:strings.LastIndex(published.Code, ".")+1] + strings.Repeat("A", 43)
		before := deliveryRequests.Load()
		if _, err := nodejoin.FetchPairedProfile(ctx, wrongPin, pairingTarget); !errors.Is(err, nodejoin.ErrPairing) || deliveryRequests.Load() != before {
			t.Fatal("the installer sent its credential before verifying the certificate")
		}
		for _, invalid := range []struct {
			code   string
			target nodejoin.PairingTarget
		}{
			{oldCode, pairingTarget},
			{published.Code, nodejoin.PairingTarget{SystemUUID: compute.NewID(), Version: version}},
			{published.Code, nodejoin.PairingTarget{SystemUUID: uuid, Version: "0.1.0-dev.126"}},
		} {
			if _, err := nodejoin.FetchPairedProfile(ctx, invalid.code, invalid.target); !errors.Is(err, nodejoin.ErrPairing) {
				t.Fatal("management served the profile for a different code, system or version")
			}
		}
	} else {
		call("POST", "/api/v1/nodes/pxe/registrations/"+compute.NewID()+"/tpm", admin, true, codeBody, 409, nil)
		call("POST", basePath+"/pairing-code", admin, true, manualCodeBody, 403, nil)
		var config struct {
			Version int    `json:"version"`
			Origin  string `json:"origin"`
			Pin     []byte `json:"pin"`
		}
		rawConfig, err := base64.RawURLEncoding.DecodeString(published.BootValue)
		must(err)
		must(json.Unmarshal(rawConfig, &config))
		config.Pin = make([]byte, sha256.Size)
		wrongConfig, err := json.Marshal(config)
		must(err)
		before := deliveryRequests.Load()
		if _, err := nodejoin.FetchTPMPairedProfile(ctx, tpm, base64.RawURLEncoding.EncodeToString(wrongConfig), pairingTarget); !errors.Is(err, nodejoin.ErrPairing) || deliveryRequests.Load() != before {
			t.Fatal("the installer sent its TPM identity before verifying the certificate")
		}
		for _, target := range []nodejoin.PairingTarget{
			{SystemUUID: compute.NewID(), Version: version},
			{SystemUUID: uuid, Version: "0.1.0-dev.129"},
		} {
			if _, err := nodejoin.FetchTPMPairedProfile(ctx, tpm, published.BootValue, target); !errors.Is(err, nodejoin.ErrPairing) {
				t.Fatal("management served a TPM profile for a different system or version")
			}
		}
		if _, err := nodejoin.FetchTPMPairedProfile(ctx, otherTPM, published.BootValue, pairingTarget); !errors.Is(err, nodejoin.ErrPairing) {
			t.Fatal("management served a TPM profile to an unapproved device")
		}
	}
	data, err := fetchProfile(ctx)
	must(err)
	defer clear(data)
	profile, err = nodejoin.DecodeProfile(bytes.NewReader(data))
	must(err)
	repeat, err := fetchProfile(ctx)
	must(err)
	defer clear(repeat)
	if !bytes.Equal(data, repeat) {
		t.Fatal("the download changed the profile during a retry")
	}
	if tpm != nil {
		envelope := lastTPMEnvelope.Load()
		if envelope == nil || bytes.Contains(*envelope, []byte(profile.Secret)) || bytes.Equal(*envelope, data) {
			t.Fatal("management sent the host profile in plaintext")
		}
		replayTPMEnvelope.Store(true)
		otherData, err := nodejoin.FetchTPMPairedProfile(ctx, otherTPM, published.BootValue, pairingTarget)
		replayTPMEnvelope.Store(false)
		if err == nil || len(otherData) != 0 {
			t.Fatal("the unapproved TPM decrypted an intercepted profile")
		}
	}
	var sealed []byte
	must(db.QueryRow(ctx, "SELECT delivery_payload FROM managed_node_joins WHERE launch_id=$1", launchID).Scan(&sealed))
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(profile.Secret)) || bytes.Equal(sealed, data) {
		t.Fatal("management stored the host profile in plaintext")
	}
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
	var persistedGrant, deliveryDigest, deliveryPayload []byte
	var host, setCluster, name string
	must(db.QueryRow(ctx, `SELECT h.id::text,h.cluster_id::text,h.name,j.grant_digest,j.delivery_digest,j.delivery_payload
		FROM host_connections h JOIN managed_node_joins j ON j.host_id=h.id WHERE j.launch_id=$1`, launchID).
		Scan(&host, &setCluster, &name, &persistedGrant, &deliveryDigest, &deliveryPayload))
	if host != receipt.HostID || setCluster != cluster || name != target.Name ||
		persistedGrant != nil || deliveryDigest != nil || deliveryPayload != nil {
		t.Fatal("registration did not preserve the agreed placement or clear the grant")
	}
	if _, err := fetchProfile(ctx); !errors.Is(err, nodejoin.ErrPairing) {
		t.Fatal("a completed registration left the profile downloadable")
	}
	if pxe {
		var summary []inventory.PXEJoinStatus
		call("GET", "/api/v1/nodes/pxe/registrations", admin, false, nil, 200, &summary)
		if len(summary) != 1 || summary[0].HostStatus != "reachable" || summary[0].SystemUUID != uuid || summary[0].TPMFingerprint != fingerprint {
			t.Fatalf("live PXE inventory status missing: %+v", summary)
		}
		call("GET", "/api/v1/nodes/pxe/registrations", foreign, false, nil, 200, &summary)
		if len(summary) != 0 {
			t.Fatal("PXE registrations from another organization were returned")
		}
	} else {
		var summary struct{ Joins []inventory.ManagedJoinStatus }
		call("GET", "/api/v1/nodes/bmc/launches", admin, false, nil, 200, &summary)
		if len(summary.Joins) != 1 || summary.Joins[0].HostStatus != "reachable" {
			t.Fatalf("live inventory status missing: %+v", summary)
		}
		call("POST", launchPath, admin, true, target, 409, nil)
	}
	call("POST", codePath, admin, true, codeBody, 409, nil)
	if !pxe || tpm != nil {
		return
	}
	call("GET", "/api/v1/nodes/local-pairing", restricted, false, nil, 403, nil)
	call("POST", "/api/v1/nodes/local-pairing", admin, false, nil, 403, nil)
	call("GET", "/api/v1/nodes/local-pairing", admin, false, nil, 409, nil)
	// Two independently registered hosts in the same datacenter.
	add := func() string {
		var id string
		must(db.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
       SELECT organization_id,datacenter_id,gen_random_uuid(),gen_random_uuid()::text,'https://'||gen_random_uuid()::text,hostname,version,kernel,capabilities,'reachable',now(),now() FROM host_connections WHERE id=$1 RETURNING id::text`, host).Scan(&id))
		return id
	}
	path := "/api/v1/nodes/pair-cluster"
	pair := inventory.PairClusterInput{Host: add(), Peer: add(), Datacenter: dc, Name: "Joined"}
	call("POST", path, restricted, true, pair, 403, nil)
	call("POST", path, admin, false, pair, 403, nil)
	call("POST", path, foreign, true, pair, 409, nil)
	invalid := pair
	invalid.Peer = invalid.Host
	call("POST", path, admin, true, invalid, 400, nil)
	invalid.Peer = host // already in a different cluster
	call("POST", path, admin, true, invalid, 409, nil)
	invalid = pair
	invalid.Name = "Managed cluster"
	call("POST", path, admin, true, invalid, 409, nil)
	var created struct{ ID string }
	call("POST", path, admin, true, pair, 201, &created)
	var count int
	must(db.QueryRow(ctx, "SELECT count(*) FROM host_connections WHERE cluster_id=$1 AND id IN ($2,$3)", created.ID, pair.Host, pair.Peer).Scan(&count))
	if count != 2 {
		t.Fatal("both hosts must be in the new cluster")
	}
	call("POST", path, admin, true, pair, 409, nil)
}
