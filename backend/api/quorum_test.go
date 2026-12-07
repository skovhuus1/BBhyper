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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	const peerURL = "https://node4.example.test:2380"
	privateBundle := quorumProvisionTestBundle(t, localAgent, clusterID, peerURL)
	publicBundle := privateBundle
	publicBundle.KeyRequestID = compute.NewID()
	publicBundle.Node.PeerTLS.Key, publicBundle.Node.ClientTLS.Key, publicBundle.Ownership.ClientKey = nil, nil, nil
	publicBundle.Ownership.EtcdCluster = 18446744073709551557
	var lost atomic.Bool
	var blocked atomic.Bool
	var recoveries, dispatched atomic.Int32
	var waitingForNode atomic.Bool
	localVM, archivedVM, foreignVM := compute.NewID(), compute.NewID(), compute.NewID()
	var recoveryVerified atomic.Bool
	register := func(account auth.User, agentID, name string, observation func(context.Context, string) cluster.QuorumObservation) string {
		t.Helper()
		operations := agent.NativeOperations{QuorumObservation: observation}
		if agentID == localAgent {
			operations.QuorumRecovery = func(_ context.Context, node string, _ struct{}) (cluster.RecoveryObservation, error) {
				if node != localAgent {
					t.Error("recovery report requested from an unexpected host")
				}
				observed := cluster.RecoveryObservedVM{ID: localVM, Owner: localAgent, State: "awaiting-verification"}
				total := 0
				if recoveryVerified.Load() {
					observed.State, observed.VerifiedAt, total = "verified", time.Now().UTC(), 1
				}
				rows := []cluster.RecoveryObservedVM{observed, {ID: archivedVM, State: "awaiting-recovery"},
					{ID: foreignVM, Owner: foreignAgent, State: "restart-held"}}
				slices.SortFunc(rows, func(a, b cluster.RecoveryObservedVM) int { return strings.Compare(a.ID, b.ID) })
				return cluster.RecoveryObservation{State: "recovering", ClusterID: clusterID, Total: len(rows), Verified: total, VMs: rows}, nil
			}
			operations.VerifyQuorumRecovery = func(_ context.Context, node string, request agent.RecoveryVerificationRequest) (agent.RecoveryVerificationReceipt, error) {
				if node != localAgent || request.ClusterID != clusterID || request.VMID != localVM {
					t.Error("verification was sent to an incorrect VM, host or cluster")
					return agent.RecoveryVerificationReceipt{}, agent.VMError{Code: "quorum_recovery_writer_changed"}
				}
				recoveryVerified.Store(true)
				return agent.RecoveryVerificationReceipt{ClusterID: clusterID, VMID: localVM, VerifiedAt: time.Now().UTC()}, nil
			}
			operations.QuorumCertificates = func(_ context.Context, node string, request cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
				if node != localAgent || request.ClusterID != clusterID || request.MemberID != "0000000000000004" ||
					request.PeerURL != peerURL {
					t.Error("the agent received a certificate request for a different reservation")
					return cluster.QuorumCertificateRequests{}, agent.VMError{Code: "quorum_certificate_invalid"}
				}
				return quorumTestCertificates(t, request, privateBundle), nil
			}
			operations.QuorumProvision = func(_ context.Context, node string, request cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
				bundle := request.Bundle
				private := bytes.Equal(bundle.Ownership.ClientKey, privateBundle.Ownership.ClientKey) &&
					bytes.Equal(bundle.Node.PeerTLS.Key, privateBundle.Node.PeerTLS.Key)
				public := bundle.Ownership.EtcdCluster == publicBundle.Ownership.EtcdCluster &&
					len(bundle.Node.PeerTLS.Key) == 0 && len(bundle.Node.ClientTLS.Key) == 0 && len(bundle.Ownership.ClientKey) == 0
				if node != localAgent || request.MemberID != "0000000000000004" ||
					(bundle.KeyRequestID == "" && !private) || (bundle.KeyRequestID != "" && !public) {
					t.Error("the reserved member received unexpected certificate material or a changed etcd ID")
					return cluster.QuorumProvisionResult{}, agent.VMError{Code: "quorum_provision_invalid"}
				}
				return cluster.QuorumProvisionResult{MemberID: request.MemberID, NodeID: node, ClusterID: clusterID,
					Ready: !waitingForNode.Load()}, nil
			}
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
	foreign := register(otherOwner, foreignAgent, "Privat fremmed vært", nil)
	for _, vm := range []struct {
		host, id, name string
		present        bool
	}{{local, localVM, "VM til kontrol", true}, {local, archivedVM, "Tidligere lokal VM", false}, {foreign, foreignVM, "Skjult fremmed VM", true}} {
		_, err := db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at,present)
			VALUES ($1,'vm',$2,jsonb_build_object('name',$3::text),now(),$4)`, vm.host, vm.id, vm.name, vm.present)
		must(err)
	}

	web := httptest.NewUnstartedServer(nil)
	origin := "http://" + web.Listener.Addr().String()
	queue := jobs.New(db, vault, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
		QuorumMembership: service.ChangeQuorumMembership,
		QuorumProvision:  service.ProvisionQuorum,
	})
	worker, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		queue.Run(worker, log, jobs.ChangeQuorumMembership, jobs.ProvisionQuorumMember)
	}()
	defer func() { stopWorker(); <-workerDone }()
	api := New(log, db, nil, authentication, features.Registry{}, service, queue, nil, nil, nil, origin, false, nil).Handler()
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
	readRecovery := func(session, id string, expected int) inventory.QuorumRecovery {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/hosts/"+id+"/quorum-recovery", nil)
		must(err)
		request.AddCookie(&http.Cookie{Name: "bbhyper-loopback-session", Value: session})
		response, err := web.Client().Do(request)
		must(err)
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		must(err)
		if response.StatusCode != expected {
			t.Fatalf("recovery response %d, want %d: %s", response.StatusCode, expected, data)
		}
		var report inventory.QuorumRecovery
		if expected == http.StatusOK {
			must(json.Unmarshal(data, &report))
			if bytes.Contains(data, []byte(foreignVM)) || bytes.Contains(data, []byte(foreignAgent)) ||
				bytes.Contains(data, []byte("Skjult fremmed VM")) {
				t.Fatalf("the response exposed another organization's resource: %s", data)
			}
		}
		return report
	}
	readRecovery(ownerSession, local, http.StatusForbidden)
	readRecovery(otherSession, local, http.StatusNotFound)
	readRecovery(administratorSession, legacy, http.StatusNotImplemented)
	currentReport := readRecovery(administratorSession, local, http.StatusOK)
	if currentReport.Total != 3 || currentReport.Verified != 0 || currentReport.Unlisted != 1 || len(currentReport.VMs) != 2 {
		t.Fatalf("incorrect recovery counts: %+v", currentReport)
	}
	for _, vm := range currentReport.VMs {
		if vm.ID == localVM && (!vm.CanVerify || vm.OwnerHostID != local || vm.Name != "VM til kontrol") ||
			vm.ID == archivedVM && (vm.CanVerify || vm.State != "awaiting-recovery" || vm.Name != "Tidligere lokal VM") {
			t.Fatalf("incorrect recovery row: %+v", vm)
		}
	}
	verifyPath := "/api/v1/hosts/" + local + "/quorum-recovery/verify"
	verifyRequest := agent.RecoveryVerificationRequest{ClusterID: clusterID, VMID: localVM}
	post(ownerSession, verifyPath, verifyRequest, true, http.StatusForbidden)
	post(administratorSession, verifyPath, verifyRequest, false, http.StatusForbidden)
	post(otherSession, verifyPath, verifyRequest, true, http.StatusNotFound)
	post(administratorSession, verifyPath, agent.RecoveryVerificationRequest{ClusterID: clusterID, VMID: foreignVM}, true, http.StatusNotFound)
	post(administratorSession, verifyPath, agent.RecoveryVerificationRequest{ClusterID: clusterID, VMID: archivedVM}, true, http.StatusNotFound)
	if recoveryVerified.Load() {
		t.Fatal("an unauthorized verification reached the selected agent")
	}
	var verification agent.RecoveryVerificationReceipt
	must(json.Unmarshal(post(administratorSession, verifyPath, verifyRequest, true, http.StatusOK), &verification))
	if verification.VMID != localVM || verification.VerifiedAt.IsZero() ||
		readRecovery(administratorSession, local, http.StatusOK).Verified != 1 {
		t.Fatalf("verification was not recorded on the selected host: %+v", verification)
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
	await := func(id, status string, attempts int) {
		t.Helper()
		until := time.Now().Add(9 * time.Second)
		for time.Now().Before(until) {
			var state string
			var count int
			must(db.QueryRow(ctx, "SELECT status,attempts FROM jobs WHERE id=$1", id).Scan(&state, &count))
			if state == status && count == attempts {
				return
			}
			time.Sleep(75 * time.Millisecond)
		}
		t.Fatalf("job did not reach %s after %d attempts", status, attempts)
	}
	await(jobID, "retrying", 1)
	var delayed bool
	must(db.QueryRow(ctx, "SELECT available_at>now()+interval '40 seconds' FROM jobs WHERE id=$1", jobID).Scan(&delayed))
	if !delayed {
		t.Fatal("automatic recovery did not allow the previous Raft lock to expire")
	}
	for attempt := 2; attempt <= 3; attempt++ {
		_, err := db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1 AND status='retrying'", jobID)
		must(err)
		if attempt == 2 {
			await(jobID, "retrying", attempt)
		} else {
			await(jobID, "recovery_required", attempt)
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
	await(jobID, "completed", 1)
	var result agent.QuorumMembershipResult
	must(db.QueryRow(ctx, "SELECT result FROM jobs WHERE id=$1", jobID).Scan(&result))
	if !result.ValidFor(operation) || dispatched.Load() != 2 || recoveries.Load() != 2 {
		t.Fatalf("unexpected confirmed receipt %+v after %d dispatches and %d recoveries", result, dispatched.Load(), recoveries.Load())
	}

	reserve := cluster.MembershipRequest{ClusterID: clusterID, MembershipAction: cluster.MembershipAction{
		ID: compute.NewID(), Kind: cluster.AddLearner, PeerURL: peerURL,
	}}
	post(administratorSession, path, reserve, true, http.StatusAccepted)
	await(reserve.ID, "completed", 1)
	certificatePath := "/api/v1/jobs/" + reserve.ID + "/quorum-certificate-requests"
	certificateInput := struct {
		ID        string `json:"id"`
		HostID    string `json:"hostId"`
		ClientURL string `json:"clientUrl"`
	}{publicBundle.KeyRequestID, local, publicBundle.Node.ClientURL}
	post(ownerSession, certificatePath, certificateInput, true, http.StatusForbidden)
	post(administratorSession, certificatePath, certificateInput, false, http.StatusForbidden)
	post(otherSession, certificatePath, certificateInput, true, http.StatusNotFound)
	post(administratorSession, "/api/v1/jobs/"+jobID+"/quorum-certificate-requests", certificateInput, true, http.StatusConflict)
	badCertificates := certificateInput
	badCertificates.ClientURL = "http://node4.example.test:2379"
	post(administratorSession, certificatePath, badCertificates, true, http.StatusBadRequest)
	badCertificates = certificateInput
	badCertificates.HostID = legacy
	post(administratorSession, certificatePath, badCertificates, true, http.StatusConflict)
	first := post(administratorSession, certificatePath, certificateInput, true, http.StatusOK)
	second := post(administratorSession, certificatePath, certificateInput, true, http.StatusOK)
	var certificates cluster.QuorumCertificateRequests
	must(json.Unmarshal(first, &certificates))
	expected := cluster.QuorumKeyRequest{ID: certificateInput.ID, ClusterID: clusterID, NodeID: localAgent,
		MemberID: "0000000000000004", PeerURL: peerURL, ClientURL: certificateInput.ClientURL}
	if !certificates.ValidFor(expected) || !bytes.Equal(first, second) {
		t.Fatal("management returned mismatched or unstable certificate requests")
	}
	provisionID := compute.NewID()
	provisionPath := "/api/v1/jobs/" + reserve.ID + "/provision-quorum-member"
	input := struct {
		ID     string                        `json:"id"`
		HostID string                        `json:"hostId"`
		Bundle cluster.QuorumProvisionBundle `json:"bundle"`
	}{provisionID, local, privateBundle}
	post(ownerSession, provisionPath, input, true, http.StatusForbidden)
	post(administratorSession, provisionPath, input, false, http.StatusForbidden)
	post(otherSession, provisionPath, input, true, http.StatusNotFound)
	post(administratorSession, "/api/v1/jobs/"+jobID+"/provision-quorum-member", input, true, http.StatusConflict)
	wrongHost := input
	wrongHost.HostID = legacy
	post(administratorSession, provisionPath, wrongHost, true, http.StatusBadRequest)
	waitingForNode.Store(true)
	jobResponse := post(administratorSession, provisionPath, input, true, http.StatusAccepted)
	if bytes.Contains(jobResponse, []byte(`"clientKey"`)) || bytes.Contains(jobResponse, []byte(`"ownership"`)) {
		t.Fatal("provisioning job response exposed the private bundle")
	}
	await(provisionID, "retrying", 1)
	var sealed []byte
	must(db.QueryRow(ctx, "SELECT ciphertext FROM quorum_provision_credentials WHERE job_id=$1", provisionID).Scan(&sealed))
	encoded, err := json.Marshal(privateBundle)
	must(err)
	if len(sealed) <= len(encoded) || bytes.Contains(sealed, privateBundle.Ownership.ClientKey) {
		t.Fatal("the queued bundle was not encrypted")
	}
	decrypted, err := vault.Open("quorum-provision:"+provisionID, sealed)
	must(err)
	if !bytes.Equal(decrypted, encoded) {
		t.Fatal("the stored credential could not be tied to the provisioning job")
	}
	clear(decrypted)
	clear(encoded)
	post(administratorSession, path, confirmation(conflict), true, http.StatusConflict)

	waitingForNode.Store(false)
	_, err = db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1 AND status='retrying'", provisionID)
	must(err)
	await(provisionID, "completed", 2)
	var discarded bool
	must(db.QueryRow(ctx, "SELECT ciphertext IS NULL FROM quorum_provision_credentials WHERE job_id=$1", provisionID).Scan(&discarded))
	if !discarded {
		t.Fatal("the completed provisioning job retained its private envelope")
	}
	var ready cluster.QuorumProvisionResult
	must(db.QueryRow(ctx, "SELECT result FROM jobs WHERE id=$1", provisionID).Scan(&ready))
	if !ready.Ready || !ready.ValidFor(cluster.QuorumProvisionRequest{MemberID: "0000000000000004", Bundle: privateBundle}) {
		t.Fatalf("the stored provisioning receipt did not match the reservation: %+v", ready)
	}
	must(json.Unmarshal(post(administratorSession, provisionPath, input, true, http.StatusAccepted), &submitted))
	if submitted.ID != provisionID || submitted.Status != "completed" {
		t.Fatalf("provision replay lost the completed job: %+v", submitted)
	}
	differentBundle := input
	differentBundle.Bundle.Ownership.Endpoints = []string{"https://node1.example.test:3380"}
	post(administratorSession, provisionPath, differentBundle, true, http.StatusConflict)
	publicInput := input
	publicInput.ID, publicInput.Bundle = compute.NewID(), publicBundle
	mixed := publicInput
	mixed.Bundle.Node.PeerTLS.Key = privateBundle.Node.PeerTLS.Key
	post(administratorSession, provisionPath, mixed, true, http.StatusBadRequest)
	post(administratorSession, provisionPath, publicInput, true, http.StatusAccepted)
	await(publicInput.ID, "completed", 1)

	if script := os.Getenv("BBHYPER_TEST_QUORUM_BROWSER"); script != "" {
		bundlePath := filepath.Join(t.TempDir(), "member.json")
		value, err := json.Marshal(publicBundle)
		must(err)
		must(os.WriteFile(bundlePath, value, 0600))
		clear(value)
		browser := exec.CommandContext(ctx, "node", script)
		browser.Env = append(os.Environ(), "BBHYPER_TEST_QUORUM_ORIGIN="+origin,
			"BBHYPER_TEST_QUORUM_SESSION="+ownerSession, "BBHYPER_TEST_QUORUM_HOST="+local,
			"BBHYPER_TEST_QUORUM_LEGACY="+legacy, "BBHYPER_TEST_QUORUM_ADMIN_SESSION="+administratorSession,
			"BBHYPER_TEST_QUORUM_SOURCE="+reserve.ID, "BBHYPER_TEST_QUORUM_BUNDLE="+bundlePath)
		browser.Stdout, browser.Stderr = os.Stdout, os.Stderr
		must(browser.Run())
	}
}

func quorumTestCertificates(t *testing.T, request cluster.QuorumKeyRequest, bundle cluster.QuorumProvisionBundle) cluster.QuorumCertificateRequests {
	t.Helper()
	csr := func(raw []byte, address string) []byte {
		t.Helper()
		block, _ := pem.Decode(raw)
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.CertificateRequest{}
		template.Subject.CommonName = request.NodeID
		if address != "" {
			endpoint, err := url.Parse(address)
			if err != nil {
				t.Fatal(err)
			}
			template.DNSNames = []string{endpoint.Hostname()}
		}
		der, err := x509.CreateCertificateRequest(rand.Reader, template, key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	}
	return cluster.QuorumCertificateRequests{Request: request, Peer: csr(bundle.Node.PeerTLS.Key, request.PeerURL),
		Server: csr(bundle.Node.ClientTLS.Key, request.ClientURL), Observer: csr(bundle.Ownership.ClientKey, "")}
}

func quorumProvisionTestBundle(t *testing.T, nodeID, clusterID, peerURL string) cluster.QuorumProvisionBundle {
	t.Helper()
	now := time.Now()
	caPublic, caPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true,
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, root, root, caPublic, caPrivate)
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	issue := func(serial int64, name string, roles ...x509.ExtKeyUsage) cluster.QuorumTLS {
		t.Helper()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{"node4.example.test"},
			NotBefore: root.NotBefore, NotAfter: root.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: roles}
		leaf.Subject.CommonName = name
		cert, err := x509.CreateCertificate(rand.Reader, leaf, root, pub, caPrivate)
		if err != nil {
			t.Fatal(err)
		}
		key, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		return cluster.QuorumTLS{CA: ca, Certificate: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
			Key: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})}
	}
	peer := issue(2, nodeID, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	server := issue(3, nodeID, x509.ExtKeyUsageServerAuth)
	observer := issue(4, nodeID, x509.ExtKeyUsageClientAuth)
	return cluster.QuorumProvisionBundle{
		Node: cluster.QuorumNodeBundle{ClusterID: clusterID, NodeID: nodeID, State: cluster.QuorumJoin,
			BindAddress: "127.0.0.1", PeerURL: peerURL, ClientURL: "https://node4.example.test:2379", PeerTLS: peer, ClientTLS: server},
		Ownership: cluster.OwnershipEnrollment{ClusterID: clusterID, NodeID: nodeID, EtcdCluster: 1,
			Endpoints: []string{"https://node1.example.test:2380"}, Certificates: ca, Client: observer.Certificate, ClientKey: observer.Key},
	}
}
