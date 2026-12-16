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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
	"virtualization-platform/backend/nodepreflight/redfish"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backend/updatecenter"
	compute "virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	update "virtualization-platform/update-engine"
)

func TestBMCInstallerLaunchAndRecovery(t *testing.T) {
	t.Run("Optical", func(t *testing.T) { testBMCInstallerLaunch(t, false) })
	t.Run("RegistrationUSB", func(t *testing.T) { testBMCInstallerLaunch(t, true) })
}

func testBMCInstallerLaunch(t *testing.T, registration bool) {
	dsn := os.Getenv("BBHYPER_TEST_BMC_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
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
	master := bytes.Repeat([]byte{27}, 32)
	authenticator, err := auth.New(db, "", master, nil)
	must(err)
	secretVault, err := secrets.New(master)
	must(err)
	organization := func() string {
		var id string
		must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('BMC installer test') RETURNING id::text").Scan(&id))
		return id
	}
	account := func(org, role string) string {
		var id string
		must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
			org, compute.NewID()+"@example.test").Scan(&id))
		_, err := db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)", id, role, org)
		must(err)
		token := make([]byte, 32)
		_, err = rand.Read(token)
		must(err)
		digest := sha256.Sum256(token)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,now()+interval '1 hour')", digest[:], id)
		must(err)
		return base64.RawURLEncoding.EncodeToString(token)
	}
	org := organization()
	admin, restricted, foreign := account(org, "super-admin"), account(org, "datacenter-admin"), account(organization(), "super-admin")
	const system = "/redfish/v1/Systems/Node"
	const collection = system + "/VirtualMedia"
	const slot = collection + "/Drive"
	const usbSlot = collection + "/Registration"
	const reset = system + "/Actions/ComputerSystem.Reset"
	const fixturePassword = "disposable Redfish test credential"
	const iso = "disposable signed installer media"
	physicalID := compute.NewID()
	var mounted, bootOnce, powered, corruptISO, loseResponse atomic.Bool
	var usbMounted, rejectUSB atomic.Bool
	var usbImage, usbCredential, pairingCode, registrationDisk atomic.Value
	var starts, inserts, bootWrites atomic.Int32
	var onReset func()
	var imageAddress string
	var management *httptest.Server
	version := "0.1.0-dev.125"
	if registration {
		version = "0.1.0-dev.129"
	}
	bmc, bmcCA := bmcTestHTTPS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+update.Image {
			if _, _, supplied := r.BasicAuth(); supplied {
				t.Error("Redfish credentials reached the ISO server")
			}
			data := iso
			if corruptISO.Load() {
				data = strings.Repeat("x", len(iso))
			}
			_, _ = io.WriteString(w, data)
			return
		}
		user, pass, authorized := r.BasicAuth()
		if !authorized || user != "operator" || pass != fixturePassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("ETag", `"fixture"`)
		value := map[string]any{"@odata.id": r.URL.Path}
		switch {
		case r.URL.Path == system && r.Method == "GET":
			power, override := "Off", "Disabled"
			if powered.Load() {
				power = "On"
			}
			if bootOnce.Load() {
				override = "Once"
			}
			value["UUID"], value["SystemType"], value["PowerState"] = physicalID, "Physical", power
			value["VirtualMedia"] = map[string]string{"@odata.id": collection}
			value["Boot"] = map[string]any{"BootSourceOverrideEnabled": override, "BootSourceOverrideTarget": "Cd",
				"BootSourceOverrideTarget@Redfish.AllowableValues": []string{"Cd"}}
			value["Actions"] = map[string]any{"#ComputerSystem.Reset": map[string]any{"target": reset, "ResetType@Redfish.AllowableValues": []string{"On"}}}
		case r.URL.Path == collection && r.Method == "GET":
			members := []map[string]string{{"@odata.id": slot}}
			if registration {
				members = append(members, map[string]string{"@odata.id": usbSlot})
			}
			value["Members"] = members
		case r.URL.Path == usbSlot && r.Method == "GET":
			value["MediaTypes"], value["Inserted"], value["WriteProtected"] = []string{"USBStick"}, usbMounted.Load(), true
			if usbMounted.Load() {
				value["Image"] = usbImage.Load()
			} else {
				value["Actions"] = map[string]any{"#VirtualMedia.InsertMedia": map[string]string{"target": usbSlot + "/Actions/VirtualMedia.InsertMedia"}}
			}
		case r.URL.Path == usbSlot+"/Actions/VirtualMedia.InsertMedia" && r.Method == "POST":
			if rejectUSB.Load() {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var body struct {
				Image, UserName, Password, TransferProtocolType string
				Inserted, WriteProtected                        bool
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || management == nil || !strings.HasPrefix(body.Image, management.URL+"/api/v1/bmc-installer-media/") ||
				body.UserName != redfish.RegistrationMediaUser || !body.Inserted || !body.WriteProtected ||
				body.TransferProtocolType != "HTTPS" || powered.Load() || !mounted.Load() {
				t.Error("invalid registration USB mount request")
				w.WriteHeader(http.StatusConflict)
				return
			}
			request := func(password, offset string) (int, []byte, http.Header) {
				req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, body.Image, nil)
				req.SetBasicAuth(body.UserName, password)
				if offset != "" {
					req.Header.Set("Range", offset)
				}
				response, err := management.Client().Do(req)
				if err != nil {
					t.Error("could not read the management USB disk over TLS")
					return 0, nil, nil
				}
				defer response.Body.Close()
				data, _ := io.ReadAll(io.LimitReader(response.Body, 2<<20))
				return response.StatusCode, data, response.Header
			}
			wrong, _ := nodejoin.RandomSecret()
			if status, _, _ := request(wrong, ""); status != http.StatusUnauthorized {
				t.Error("registration disk accepted a different credential")
			}
			status, sector, headers := request(body.Password, "bytes=0-511")
			fullStatus, disk, _ := request(body.Password, "")
			if status != 206 || len(sector) != 512 || headers.Get("Cache-Control") != "no-store" || fullStatus != 200 || len(disk) != 1440*1024 ||
				!bytes.Equal(sector, disk[:512]) {
				t.Error("BMC did not receive a private, range-readable FAT disk over HTTPS")
				w.WriteHeader(http.StatusConflict)
				return
			}
			code, _, _ := strings.Cut(string(disk[33*512:]), "\x00")
			if _, err := nodejoin.FetchPairedProfile(r.Context(), code, nodejoin.PairingTarget{SystemUUID: physicalID, Version: version}); err == nil {
				t.Error("the BMC registration code worked before the power request was recorded")
			}
			registrationDisk.Store(bytes.Clone(disk))
			usbImage.Store(body.Image)
			usbCredential.Store(body.Password)
			pairingCode.Store(code)
			usbMounted.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		case r.URL.Path == slot && r.Method == "GET":
			value["MediaTypes"], value["Inserted"], value["WriteProtected"] = []string{"DVD"}, mounted.Load(), true
			if mounted.Load() {
				value["Image"] = imageAddress
			}
			value["Actions"] = map[string]any{"#VirtualMedia.InsertMedia": map[string]string{"target": slot + "/Actions/VirtualMedia.InsertMedia"}}
		case r.URL.Path == slot+"/Actions/VirtualMedia.InsertMedia" && r.Method == "POST":
			var body struct {
				Image                    string
				Inserted, WriteProtected bool
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Image != imageAddress || !body.Inserted || !body.WriteProtected || powered.Load() {
				t.Error("invalid optical mount request")
				w.WriteHeader(http.StatusConflict)
				return
			}
			inserts.Add(1)
			mounted.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		case r.URL.Path == system && r.Method == "PATCH":
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("If-Match") != `"fixture"` || !mounted.Load() ||
				string(body) != `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}` {
				t.Error("boot override bypassed the verified mount or revision")
				w.WriteHeader(http.StatusConflict)
				return
			}
			bootWrites.Add(1)
			bootOnce.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		case r.URL.Path == reset && r.Method == "POST":
			body, _ := io.ReadAll(r.Body)
			var journaled bool
			err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bmc_installer_launches
				WHERE system_uuid=$1 AND status='running' AND power_requested_at IS NOT NULL)`, physicalID).Scan(&journaled)
			if err != nil || !journaled || !mounted.Load() || !bootOnce.Load() || (registration && !usbMounted.Load()) || string(body) != `{"ResetType":"On"}` {
				t.Errorf("power request bypassed journal or optical boot: %v", err)
				w.WriteHeader(http.StatusConflict)
				return
			}
			starts.Add(1)
			if loseResponse.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			powered.Store(true)
			if onReset != nil {
				onReset()
			}
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(value)
	}))
	imageAddress = bmc.URL + "/" + update.Image
	dir := t.TempDir()
	put := func(name string, body []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		must(os.WriteFile(path, body, 0600))
		return path
	}
	put(update.Image, []byte(iso))
	put(update.Package, []byte("package"))
	put(update.SBOM, []byte("sbom"))
	caFile := put("media-ca.crt", bmcCA)
	root, err := os.OpenRoot(dir)
	must(err)
	defer root.Close()
	manifest, err := update.CreateManifest(root, version, "development", strings.Repeat("a", 40))
	must(err)
	payload, err := json.Marshal(manifest)
	must(err)
	pub, signingKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	wireKey, err := x509.MarshalPKIXPublicKey(pub)
	must(err)
	put("release.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: wireKey}))
	put(update.ManifestFile, payload)
	put(update.SignatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(signingKey, payload))))
	t.Setenv("BBHYPER_UPDATE_TRUST_DIR", dir)
	t.Setenv("BBHYPER_BMC_INSTALLER_BUNDLE", dir)
	t.Setenv("BBHYPER_BMC_INSTALLER_URL", imageAddress)
	t.Setenv("BBHYPER_BMC_INSTALLER_CA_FILE", caFile)
	updates := updatecenter.Load()
	var handler http.Handler
	var inv *inventory.Service
	var datacenter, nodeAddress string
	origin := "https://management.example.test"
	if registration {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		must(err)
		cert := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		raw, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
		must(err)
		inv = inventory.New(db, secretVault, &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: private}, time.Hour)
		must(db.QueryRow(ctx, "INSERT INTO datacenters (organization_id,name) VALUES ($1,'Provisioned') RETURNING id::text", org).Scan(&datacenter))
		nodeAddress, _, err = net.SplitHostPort(bmc.Listener.Addr().String())
		must(err)
		management = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
		defer management.Close()
		origin = management.URL
		t.Setenv("BBHYPER_NODE_JOIN_WEB_CERT_FILE", put("web.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: management.Certificate().Raw})))
	}
	installer := bmcinstall.New(db, secretVault, updates, inv)
	media, err := installer.Media()
	must(err)
	handler = New(log, db, nil, authenticator, features.Registry{}, inv, nil, nil, nil, nil, origin, true, installer, updates).Handler()
	call := func(method, path, session string, csrf bool, input any, expected int, output any) {
		t.Helper()
		raw, err := json.Marshal(input)
		must(err)
		r := httptest.NewRequest(method, origin+"/api/v1/nodes/bmc/launches"+path, bytes.NewReader(raw)).WithContext(ctx)
		r.AddCookie(&http.Cookie{Name: "__Host-bbhyper-session", Value: session})
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		if csrf {
			r.Header.Set("X-CSRF-Token", authenticator.CSRFToken(session))
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != expected || strings.Contains(w.Body.String(), fixturePassword) {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, expected, w.Body.String())
		}
		if output != nil {
			must(json.NewDecoder(w.Body).Decode(output))
		}
	}
	credentials := bmcinstall.Credentials{Username: "operator", Password: fixturePassword, Certificate: string(bmcCA)}
	approval := bmcinstall.Approval{ID: compute.NewID(), Target: bmcinstall.Target{Origin: bmc.URL, System: system, UUID: physicalID},
		Slot: slot, Manifest: media.ID, Confirmed: true, Credentials: credentials}
	if registration {
		approval.Registration = &bmcinstall.RegistrationApproval{Slot: usbSlot,
			ManagedJoinTarget: inventory.ManagedJoinTarget{Name: "Provisioned host", Address: nodeAddress, DatacenterID: datacenter}}
		bad := approval
		selection := *approval.Registration
		selection.DatacenterID = compute.NewID()
		bad.Registration = &selection
		call("POST", "", admin, true, bad, 409, nil)
		var queued bool
		must(db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM bmc_installer_launches WHERE id=$1)", bad.ID).Scan(&queued))
		if queued {
			t.Fatal("an invalid registration left a bootable launch")
		}
	}
	call("GET", "", restricted, false, nil, 403, nil)
	call("POST", "", restricted, true, approval, 403, nil)
	call("POST", "", admin, false, approval, 403, nil)
	approval.Confirmed = false
	call("POST", "", admin, true, approval, 400, nil)
	approval.Confirmed = true
	call("POST", "", admin, true, approval, 202, nil)
	call("POST", "", admin, true, approval, 202, nil)
	if registration {
		changed := approval
		selection := *approval.Registration
		selection.Name = "Changed host name"
		changed.Registration = &selection
		call("POST", "", admin, true, changed, 409, nil)
		call("POST", "/"+approval.ID+"/pairing-code", admin, true, approval.Registration.ManagedJoinTarget, 403, nil)
	}
	another := approval
	another.ID = compute.NewID()
	call("POST", "", admin, true, another, 409, nil)
	call("POST", "/"+approval.ID+"/check", foreign, true, credentials, 404, nil)
	var sealed []byte
	must(db.QueryRow(ctx, "SELECT credentials FROM bmc_installer_launches WHERE id=$1", approval.ID).Scan(&sealed))
	if len(sealed) < 32 || bytes.Contains(sealed, []byte(fixturePassword)) {
		t.Fatal("the queued password was not encrypted")
	}
	startWorker := func(service *bmcinstall.Service) (context.CancelFunc, <-chan struct{}) {
		worker, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); service.Run(worker, log) }()
		t.Cleanup(func() { stop(); <-done })
		return stop, done
	}
	waitStatus := func(id, expect string) {
		t.Helper()
		for {
			var state, reason string
			must(db.QueryRow(ctx, "SELECT status,reason,credentials FROM bmc_installer_launches WHERE id=$1", id).
				Scan(&state, &reason, &sealed))
			if state == expect {
				if len(sealed) != 0 {
					t.Fatal("terminal attempt retained encrypted credentials")
				}
				return
			}
			if state == "failed" || state == "needs_check" || state == "started" {
				t.Fatalf("unexpected terminal status %q (%s) instead of %q", state, reason, expect)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("waiting for %s; last status %s", expect, state)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	first, stop := context.WithCancel(ctx)
	onReset = stop
	ended := make(chan struct{})
	go func() { defer close(ended); installer.Run(first, log) }()
	select {
	case <-ended:
	case <-ctx.Done():
		t.Fatal("launch did not reach the simulated management stop")
	}
	onReset = nil
	if starts.Load() != 1 || inserts.Load() != 1 || bootWrites.Load() != 1 {
		t.Fatal("the installer did not mount and send exactly one recorded power request")
	}
	_, err = db.Exec(ctx, "UPDATE bmc_installer_launches SET lease_until=now()-interval '1 second' WHERE id=$1", approval.ID)
	must(err)
	_, _ = startWorker(bmcinstall.New(db, secretVault, updates, inv))
	waitStatus(approval.ID, "started")
	if starts.Load() != 1 {
		t.Fatal("recovering after a management stop repeated the power request")
	}
	if registration {
		code, ok := pairingCode.Load().(string)
		if !ok || code == "" {
			t.Fatal("the BMC did not receive a registration code")
		}
		// Read the FAT directory entry on the actual HTTPS-delivered medium.
		if mcopy, err := exec.LookPath("mcopy"); err == nil {
			image := filepath.Join(t.TempDir(), "registration.img")
			disk := registrationDisk.Load().([]byte)
			must(os.WriteFile(image, disk, 0600))
			clear(disk)
			payload, err := exec.CommandContext(ctx, mcopy, "-i", image, "::BBHJOIN.KEY", "-").Output()
			must(err)
			must(os.Remove(image))
			if !bytes.Equal(payload, []byte(code)) {
				t.Fatal("registration FAT contents differ")
			}
			code = string(payload)
			clear(payload)
		} else if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("mtools required to read the registration medium")
		}
		target := nodejoin.PairingTarget{SystemUUID: physicalID, Version: version}
		profileJSON, err := nodejoin.FetchPairedProfile(ctx, code, target)
		must(err)
		profile, err := nodejoin.DecodeProfile(bytes.NewReader(profileJSON))
		clear(profileJSON)
		must(err)
		parent := t.TempDir()
		node, err := nodejoin.PrepareListener(parent, profile)
		must(err)
		agentID := compute.NewID()
		startAgent := func(binding nodejoin.Listener) *http.Server {
			controller, err := agent.ServerTLS(binding.Authority)
			must(err)
			controller.Certificates = []tls.Certificate{binding.Certificate}
			handler, err := agent.Handler(binding.Token, agentID, func(context.Context) (agent.Snapshot, error) {
				return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, SystemUUID: physicalID, Hostname: "provisioned", Version: version, Kernel: "6.12.1", Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "provisioned", Node: "provisioned", Status: "online"}}}, nil
			}, nil, nil, nil, nil, nil, nil, nil)
			must(err)
			fixture := &http.Server{TLSConfig: controller, Handler: handler}
			listener, err := net.Listen("tcp4", binding.Bind)
			must(err)
			go fixture.ServeTLS(listener, "", "")
			t.Cleanup(func() { fixture.Close() })
			return fixture
		}
		fixture := startAgent(node)
		claim := nodejoin.Claim{AgentID: agentID, Token: node.Token,
			Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate.Certificate[0]}))}
		receipt, err := nodejoin.Enroll(ctx, profile, claim)
		must(err)
		must(fixture.Close())
		restarted, err := nodejoin.ReadListener(filepath.Join(parent, nodejoin.ListenerDirName))
		must(err)
		if restarted.Token != node.Token || !bytes.Equal(restarted.Certificate.Certificate[0], node.Certificate.Certificate[0]) {
			t.Fatal("listener identity changed after restart")
		}
		startAgent(restarted)
		actor, err := authenticator.CurrentUser(ctx, admin)
		must(err)
		must(inv.Refresh(ctx, actor, receipt.HostID))
		var cleaned bool
		must(db.QueryRow(ctx, `SELECT j.grant_digest IS NULL AND j.delivery_digest IS NULL AND j.delivery_payload IS NULL AND j.registration_media IS NULL AND h.status='reachable' AND h.agent_id=$2 FROM managed_node_joins j JOIN host_connections h ON j.host_id=h.id WHERE j.launch_id=$1`, approval.ID, agentID).Scan(&cleaned))
		if !cleaned {
			t.Fatal("bootstrapping material survived registration or refreshed identity changed")
		}
		if _, err := nodejoin.FetchPairedProfile(ctx, code, target); err == nil {
			t.Fatal("registration code survived enrollment")
		}
		var placed string
		must(db.QueryRow(ctx, "SELECT datacenter_id::text FROM host_connections WHERE id=$1", receipt.HostID).Scan(&placed))
		if placed != datacenter {
			t.Fatal("the registered agent did not land in the approved datacenter")
		}
		var stored []byte
		must(db.QueryRow(ctx, "SELECT registration_media FROM managed_node_joins WHERE launch_id=$1", approval.ID).Scan(&stored))
		if stored != nil {
			t.Fatal("the registration image credential survived enrollment")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, usbImage.Load().(string), nil)
		must(err)
		req.SetBasicAuth(redfish.RegistrationMediaUser, usbCredential.Load().(string))
		response, err := management.Client().Do(req)
		must(err)
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatal("the consumed registration image was still available")
		}
	}
	var isolated struct{ Launches []bmcinstall.Launch }
	call("GET", "", foreign, false, nil, 200, &isolated)
	if len(isolated.Launches) != 0 {
		t.Fatal("BMC launch history crossed the organization boundary")
	}

	powered.Store(false)
	bootOnce.Store(false)
	mounted.Store(false)
	usbMounted.Store(false)
	corruptISO.Store(true)
	call("POST", "", admin, true, another, 202, nil)
	waitStatus(another.ID, "failed")
	if starts.Load() != 1 || inserts.Load() != 1 {
		t.Fatal("the changed ISO reached optical mount or power-on")
	}
	corruptISO.Store(false)
	loseResponse.Store(true)
	another.ID = compute.NewID()
	call("POST", "", admin, true, another, 202, nil)
	waitStatus(another.ID, "needs_check")
	var observed bmcinstall.Launch
	call("POST", "/"+another.ID+"/check", admin, true, credentials, 200, &observed)
	if observed.Status != "needs_check" || observed.Power != "Off" {
		t.Fatalf("unexpected power status: %+v", observed)
	}
	powered.Store(true)
	call("POST", "/"+another.ID+"/check", admin, true, credentials, 200, &observed)
	if observed.Status != "started" || starts.Load() != 2 || inserts.Load() != 2 || bootWrites.Load() != 2 {
		t.Fatal("checking the ambiguous power result triggered another write or did not confirm the launch")
	}
	if registration {
		powered.Store(false)
		bootOnce.Store(false)
		mounted.Store(false)
		usbMounted.Store(false)
		rejectUSB.Store(true)
		another.ID = compute.NewID()
		call("POST", "", admin, true, another, 202, nil)
		waitStatus(another.ID, "failed")
		var reason string
		must(db.QueryRow(ctx, "SELECT reason FROM bmc_installer_launches WHERE id=$1", another.ID).Scan(&reason))
		if reason != "registration_media_not_mounted" || starts.Load() != 2 || bootWrites.Load() != 2 {
			t.Fatal("the BMC proceeded after refusing the registration disk")
		}
	}
}

func bmcTestHTTPS(t *testing.T, handler http.Handler) (*httptest.Server, []byte) {
	t.Helper()
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip net.IP
	for _, address := range interfaces {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && network.IP.IsPrivate() {
			ip = network.IP.To4()
			break
		}
	}
	if ip == nil {
		t.Fatal("the BMC integration fixture requires a private IPv4 interface")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{ip}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	if err := server.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	server.Listener, err = net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: private}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
}
