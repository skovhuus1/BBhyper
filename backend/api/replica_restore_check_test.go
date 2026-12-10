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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestReplicaExerciseAPI(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_REPLICA_EXERCISE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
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
	defer cancel()
	must(migrations.Apply(ctx, db, log))
	idFrom := func(query string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, query, args...).Scan(&id))
		return id
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, query, args...)
		must(err)
	}
	organization := idFrom("INSERT INTO organizations(name) VALUES ('Replica exercises') RETURNING id::text")
	other := idFrom("INSERT INTO organizations(name) VALUES ('Other exercises') RETURNING id::text")
	account := func(org, role string) (string, string) {
		t.Helper()
		id := idFrom("INSERT INTO users(organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			org, compute.NewID()+"@example.test")
		exec("INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)", id, role, org)
		raw := make([]byte, 32)
		_, err := rand.Read(raw)
		must(err)
		digest := sha256.Sum256(raw)
		exec("INSERT INTO sessions(token_digest,user_id,expires_at) VALUES ($1,$2,now()+interval '1 hour')", digest[:], id)
		return id, base64.RawURLEncoding.EncodeToString(raw)
	}
	actor, session := account(organization, "datacenter-admin")
	_, unprivileged := account(organization, "backup-admin")
	_, foreign := account(other, "datacenter-admin")
	key := bytes.Repeat([]byte{27}, 32)
	vault, err := secrets.New(key)
	must(err)
	authentication, err := auth.New(db, "", key, nil)
	must(err)

	vm, sourceStore, store, replica := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	agentID, pointID, exerciseID := compute.NewID(), compute.NewID(), compute.NewID()
	digest := strings.Repeat("a", 64)
	captured := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	dependentVM, independentVM := compute.NewID(), compute.NewID()
	dependentPoint, independentPoint, newerPoint := compute.NewID(), compute.NewID(), compute.NewID()
	known := map[string]string{pointID: vm, dependentPoint: dependentVM, independentPoint: independentVM, newerPoint: vm}
	invocations := make(chan string, 20)
	token := base64.RawURLEncoding.EncodeToString(key)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	must(err)
	identity := &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: private}
	nodeTLS, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	must(err)
	var calls atomic.Int32
	var networkReady atomic.Bool
	networkJobs := make(chan string, 16)
	relayPrimary := &relayTestAgent{first: true, captured: captured, opens: make(chan relayTestOpen, 8)}
	handler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
		return agent.Snapshot{}, agent.ErrProtocol
	}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
		ReplicaExerciseStream: func(ctx context.Context, id string) (net.Conn, error) { return relayPrimary.dial(t, ctx, id) },
		CheckReplicaRestore: func(_ context.Context, id string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
			if input.VMID != known[input.PointID] || input.ReplicaID != replica || input.StoreID != store || input.ManifestSHA256 != digest {
				t.Errorf("exercise escaped the confirmed point: %+v", input)
				return backup.ReplicaRestoreCheckStatus{}, agent.ErrProtocol
			}
			if calls.Add(1) == 1 {
				return backup.ReplicaRestoreCheckStatus{RestoreCheckStatus: backup.RestoreCheckStatus{State: "pending"}}, nil
			}
			invocations <- input.PointID
			report := &backup.RestoreReport{ID: id, RecoveryPointID: input.PointID, ManifestSHA256: digest, TestVMID: compute.NewID(),
				StartedAt: captured.Add(time.Minute), FinishedAt: captured.Add(65 * time.Second), BackupCompleted: true,
				IntegrityVerified: true, BootVerified: true, GuestAgentVerified: true, RestoreTested: true, CleanupCompleted: true}
			status := backup.ReplicaRestoreCheckStatus{CapturedAt: captured, ActualRPOSeconds: backup.RecoverySeconds(captured, report.StartedAt)}
			status.Report = report
			if input.Application == "/bin/false" {
				report.ApplicationHealthStatus, report.ErrorCode = "failed", "backup_check_application_failed"
				status.State, status.ErrorCode = "failed", report.ErrorCode
			} else {
				report.ApplicationHealthStatus, report.ReadyAt = "not-run", captured.Add(64*time.Second)
				status.State, status.ActualRTOSeconds = "completed", backup.RecoverySeconds(report.StartedAt, report.ReadyAt)
			}
			return status, nil
		},
		CheckReplicaNetwork: func(_ context.Context, id string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
			if len(input.VMs) != 2 || input.VMs[0].PointID != newerPoint || input.VMs[1].PointID != dependentPoint ||
				input.VMs[0].IPv4 != "192.0.2.21/24" || input.VMs[1].IPv4 != "192.0.2.22/24" ||
				input.VMs[0].Segment != "test" || input.VMs[1].Segment != "test" ||
				len(input.VMs[1].DependsOn) != 1 || input.VMs[1].DependsOn[0] != input.VMs[0].VMID {
				t.Errorf("exercise request did not preserve points, network and ordering: %+v", input)
				return backup.ReplicaNetworkExerciseStatus{}, agent.ErrProtocol
			}
			for _, vm := range input.VMs {
				if vm.VMID != known[vm.PointID] || vm.ReplicaID != replica || vm.StoreID != store || vm.ManifestSHA256 != digest {
					t.Errorf("exercise escaped the confirmed point: %+v", vm)
					return backup.ReplicaNetworkExerciseStatus{}, agent.ErrProtocol
				}
			}
			networkJobs <- id
			if !networkReady.Load() {
				return backup.ReplicaNetworkExerciseStatus{State: "pending"}, nil
			}
			return testNetworkExerciseReport(input, captured), nil
		},
	})
	must(err)
	node := httptest.NewUnstartedServer(handler)
	node.TLS = nodeTLS
	node.StartTLS()
	defer node.Close()
	newHost := func(name, endpoint, remoteID string, caps agent.Capabilities) string {
		return idFrom(`WITH site AS (INSERT INTO datacenters(organization_id,name) VALUES ($1,$2) RETURNING id)
			INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,
				hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			SELECT $1,id,$3,$2,$4,'replica','1','6.12',$5,'reachable',now(),now() FROM site RETURNING host_connections.id::text`,
			organization, name, remoteID, endpoint, caps)
	}
	source := newHost("Primary", "https://primary.test", compute.NewID(), agent.Capabilities{})
	target := newHost("Secondary", node.URL, agentID, agent.Capabilities{VMReplicaRestoreCheck: true,
		VMDataStores: []backup.LocalBackupStorage{{ID: store, Name: "Target disk", CapacityBytes: 2 << 30, FreeBytes: 1 << 30}}})
	credentials, err := json.Marshal(map[string]string{"token": token,
		"tlsCertificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
	must(err)
	ciphertext, err := vault.Seal("host:"+target, credentials)
	must(err)
	exec("INSERT INTO host_credentials(host_id,ciphertext) VALUES ($1,$2)", target, ciphertext)
	exec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES ($1,'vm',$2,$3,now())`,
		source, vm, agent.Resource{Kind: "vm", ExternalID: vm, Name: "Production test VM"})
	spec := backup.ReplicaTransferSpec{VMID: vm, PointID: pointID, ManifestSHA256: digest}
	result := jobs.PeerReplicationResult{
		SourcePoint: compute.LocalQCOW2ReplicaPoint{OperationID: pointID, ReplicaID: replica, DestinationStoreID: sourceStore,
			ManifestSHA256: digest, CapturedAt: captured, FullDisks: 1},
		Transfer: spec,
		Receipt: &agent.ReplicaPeerReceipt{TransferID: pointID, ReplicaID: replica, StoreID: store,
			ReplicaTransferReceipt: backup.ReplicaTransferReceipt{ReplicaTransferSpec: spec,
				CapturedAt: captured, ConfirmedAt: captured.Add(time.Second), BytesReceived: 4096}},
	}
	input := jobs.PeerReplicationRequest{VMID: vm, SourceStoreID: sourceStore, DestinationHostID: target, DestinationStoreID: store}
	exec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,result,status)
		VALUES ($1,$2,$3,$4,'vm.storage.replicate-peer',$5,$6,'completed')`, pointID, organization, actor, source, input, result)

	inventoryService := inventory.New(db, vault, identity, time.Minute)
	queue := jobs.New(db, vault, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
		CheckReplicaRestore: inventoryService.CheckReplicaRestore, CheckReplicaNetwork: inventoryService.CheckReplicaNetwork,
		OpenReplicaParticipant: inventoryService.OpenReplicaExerciseParticipant,
	})
	s := &Server{db: db, auth: authentication, log: log, inventory: inventoryService, jobs: queue, origin: "https://recovery.test"}
	management := s.Handler()
	request := func(method, path, session string, csrf bool, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", s.origin)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if session != "" {
			req.AddCookie(&http.Cookie{Name: s.cookieName(), Value: session})
		}
		if csrf {
			req.Header.Set("X-CSRF-Token", authentication.CSRFToken(session))
		}
		response := httptest.NewRecorder()
		management.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}
	const catalog = "/api/v1/recovery/replica-points"
	path := catalog + "/" + pointID + "/exercises"
	inspect := func(session string) []jobs.ReplicaExercisePoint {
		t.Helper()
		var page struct{ Points []jobs.ReplicaExercisePoint }
		must(json.Unmarshal(request(http.MethodGet, catalog, session, false, "", http.StatusOK), &page))
		return page.Points
	}
	payload := func(id, options string) string { return `{"id":"` + id + `","timeoutSeconds":240` + options + `}` }
	request(http.MethodGet, catalog, unprivileged, false, "", http.StatusForbidden)
	if points := inspect(foreign); len(points) != 0 {
		t.Fatalf("cross-organization replica data: %+v", points)
	}
	request(http.MethodPost, path, foreign, true, payload(exerciseID, ""), http.StatusNotFound)
	request(http.MethodPost, path, session, false, payload(exerciseID, ""), http.StatusForbidden)
	request(http.MethodPost, path, session, true, payload(exerciseID, `,"destinationHostId":"other"`), http.StatusBadRequest)
	if points := inspect(session); len(points) != 1 || !points[0].Available || points[0].Receipt.PointID != pointID ||
		points[0].VMName != "Production test VM" || points[0].StoreName != "Target disk" {
		t.Fatalf("exercise did not list the confirmed destination point: %+v", points)
	}
	exec("UPDATE host_connections SET last_contact=now()-interval '3 minutes' WHERE id=$1", target)
	request(http.MethodPost, path, session, true, payload(exerciseID, ""), http.StatusConflict)
	exec("UPDATE host_connections SET last_contact=now() WHERE id=$1", target)
	request(http.MethodPost, path, session, true, payload(exerciseID, ""), http.StatusAccepted)
	request(http.MethodPost, path, session, true, payload(compute.NewID(), ""), http.StatusConflict)
	exec("UPDATE host_connections SET status='unreachable' WHERE id=$1", target)
	request(http.MethodPost, path, session, true, payload(exerciseID, ""), http.StatusAccepted)
	request(http.MethodPost, path, session, true, payload(exerciseID, `,"application":"/bin/false"`), http.StatusConflict)
	exec("UPDATE host_connections SET status='reachable' WHERE id=$1", target)
	exec("UPDATE jobs SET status='recovery_required' WHERE id=$1", exerciseID)
	request(http.MethodPost, "/api/v1/jobs/"+exerciseID+"/resume-replica-exercise", session, true, "", http.StatusNoContent)
	startWorker := func(run func(context.Context)) func() {
		work, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); run(work) }()
		stopAndWait := func() { stop(); <-done }
		t.Cleanup(stopAndWait)
		return stopAndWait
	}
	runJobs := func(work context.Context) { queue.Run(work, log, jobs.CheckReplicaRestore) }
	stopJobs := startWorker(runJobs)
	await := func(id, want string) jobs.Detail {
		t.Helper()
		for {
			job, err := queue.Get(ctx, organization, id)
			must(err)
			if job.Status == want {
				return job
			}
			if job.Status == "failed" || job.Status == "recovery_required" {
				t.Fatalf("exercise failed while expecting %s: %+v", want, job)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("exercise remained in %s: %+v", job.Status, job)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	completed := await(exerciseID, "completed")
	points := inspect(session)
	if completed.HostID != target || calls.Load() != 2 || len(points) != 1 || points[0].LastExercise == nil {
		t.Fatalf("pending exercise did not complete on the destination: %d, %+v", calls.Load(), points)
	}
	report := points[0].LastExercise.Result
	if report == nil || report.ActualRPOSeconds == nil || *report.ActualRPOSeconds != 60 ||
		report.ActualRTOSeconds == nil || *report.ActualRTOSeconds != 4 {
		t.Fatalf("measured RPO or RTO was lost: %+v", report)
	}
	failedID := compute.NewID()
	request(http.MethodPost, path, session, true, payload(failedID, `,"application":"/bin/false"`), http.StatusAccepted)
	failed := await(failedID, "failed")
	var failedReport backup.ReplicaRestoreCheckStatus
	must(json.Unmarshal(failed.Result, &failedReport))
	if failed.ErrorCode != "backup_check_application_failed" || failedReport.Report == nil ||
		!failedReport.Report.BootVerified || failedReport.ActualRTOSeconds != nil {
		t.Fatalf("failed application check recorded readiness: %+v, %+v", failed, failedReport)
	}
	stopJobs()
	revokedID := compute.NewID()
	request(http.MethodPost, path, session, true, payload(revokedID, ""), http.StatusAccepted)
	exec("DELETE FROM role_assignments WHERE user_id=$1", actor)
	stopJobs = startWorker(runJobs)
	revoked := await(revokedID, "failed")
	if revoked.ErrorCode != "vm_replica_check_permission_revoked" || calls.Load() != 3 {
		t.Fatalf("revoked operator reached the destination: %+v, calls=%d", revoked, calls.Load())
	}
	stopJobs()

	t.Run("recovery_plan", func(t *testing.T) {
		<-invocations
		<-invocations
		exec("INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES ($1,'datacenter-admin','organization',$2)", actor, organization)
		seed := func(vmID, point string) {
			spec := backup.ReplicaTransferSpec{VMID: vmID, PointID: point, ManifestSHA256: digest}
			receipt := *result.Receipt
			receipt.TransferID, receipt.ReplicaTransferSpec = point, spec
			saved := result
			saved.Transfer, saved.Receipt, saved.SourcePoint.OperationID = spec, &receipt, point
			input.VMID = vmID
			exec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,result,status)
				VALUES ($1,$2,$3,$4,'vm.storage.replicate-peer',$5,$6,'completed')`, point, organization, actor, source, input, saved)
		}
		seed(dependentVM, dependentPoint)
		seed(independentVM, independentPoint)
		primary := idFrom("SELECT datacenter_id::text FROM host_connections WHERE id=$1", source)
		secondary := idFrom("SELECT datacenter_id::text FROM host_connections WHERE id=$1", target)
		member := func(id string, dependencies ...string) jobs.RecoveryPlanVM {
			return jobs.RecoveryPlanVM{VMID: id, SourceHostID: source, DestinationHostID: target, DestinationStoreID: store,
				DependsOn: dependencies, RestoreCheckSettings: backup.RestoreCheckSettings{TimeoutSeconds: 240}}
		}
		config := jobs.RecoveryPlanInput{Name: "Website recovery", PrimaryDatacenterID: primary, SecondaryDatacenterID: secondary,
			RPOSeconds: 300, RTOSeconds: 200, VMs: []jobs.RecoveryPlanVM{member(vm), member(dependentVM, vm)}}
		const plansPath = "/api/v1/recovery/plans"
		planID := compute.NewID()
		planPath := plansPath + "/" + planID
		body := func(value any) string {
			raw, err := json.Marshal(value)
			must(err)
			return string(raw)
		}
		save := func(input jobs.RecoveryPlanInput, revision, cookie string, status int) jobs.RecoveryPlan {
			t.Helper()
			result := request(http.MethodPut, planPath, cookie, true, body(map[string]any{"revision": revision, "config": input}), status)
			var plan jobs.RecoveryPlan
			if status == http.StatusOK {
				must(json.Unmarshal(result, &plan))
			}
			return plan
		}
		request(http.MethodGet, plansPath, unprivileged, false, "", http.StatusForbidden)
		bad := config
		bad.VMs = []jobs.RecoveryPlanVM{config.VMs[1], config.VMs[0]}
		save(bad, "", session, http.StatusBadRequest)
		save(config, "", foreign, http.StatusConflict)
		plan := save(config, "", session, http.StatusOK)
		if replay := save(config, "", session, http.StatusOK); replay.Revision != plan.Revision {
			t.Fatalf("replayed creation changed the plan revision: %+v", replay)
		}
		runPath := planPath + "/runs"
		start := func(run, revision, cookie string, status int) jobs.RecoveryPlanRun {
			t.Helper()
			result := request(http.MethodPost, runPath, cookie, true, body(map[string]string{"id": run, "revision": revision}), status)
			var started jobs.RecoveryPlanRun
			if status == http.StatusAccepted {
				must(json.Unmarshal(result, &started))
			}
			return started
		}
		readRun := func(id string) jobs.RecoveryPlanRunDetail {
			t.Helper()
			var detail jobs.RecoveryPlanRunDetail
			must(json.Unmarshal(request(http.MethodGet, "/api/v1/recovery/plan-runs/"+id, session, false, "", http.StatusOK), &detail))
			return detail
		}
		awaitRun := func(id string, ready func(jobs.RecoveryPlanRunDetail) bool) jobs.RecoveryPlanRunDetail {
			t.Helper()
			for {
				detail := readRun(id)
				if ready(detail) {
					return detail
				}
				select {
				case <-ctx.Done():
					t.Fatalf("recovery plan stalled: %+v", detail)
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
		run := compute.NewID()
		start(run, plan.Revision, foreign, http.StatusNotFound)
		start(run, plan.Revision, session, http.StatusAccepted)
		start(compute.NewID(), plan.Revision, session, http.StatusConflict)
		changed := config
		changed.Name = "Edited plan"
		changed.VMs = []jobs.RecoveryPlanVM{member(vm), member(dependentVM, vm), member(independentVM)}
		changed.VMs[0].Application = "/bin/false"
		edited := save(changed, plan.Revision, session, http.StatusOK)
		save(config, plan.Revision, session, http.StatusConflict)
		if replay := start(run, plan.Revision, session, http.StatusAccepted); replay.PlanRevision != plan.Revision {
			t.Fatalf("replayed run lost its original revision: %+v", replay)
		}
		seed(vm, newerPoint)
		coordinator := func(work context.Context) { queue.RunRecoveryPlanExercises(work, log) }
		stopFirst, stopSecond := startWorker(coordinator), startWorker(coordinator)
		enqueued := awaitRun(run, func(detail jobs.RecoveryPlanRunDetail) bool {
			return len(detail.Steps) == 2 && detail.Steps[0].JobID != ""
		})
		if enqueued.Steps[0].PointID != pointID || enqueued.Steps[1].Status != "pending" || enqueued.Steps[1].JobID != "" {
			t.Fatalf("the coordinator changed a point or started a dependent VM early: %+v", enqueued.Steps)
		}
		stopFirst()
		stopSecond()
		startWorker(coordinator)
		startWorker(coordinator)
		startWorker(runJobs)
		verified := awaitRun(run, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
		if verified.Status != "completed" || verified.Config.Name != config.Name || verified.Steps[0].JobID != enqueued.Steps[0].JobID ||
			verified.ActualRTOSeconds == nil || verified.RTOTargetMet == nil || !*verified.RTOTargetMet ||
			verified.ActualRPOSeconds == nil || verified.RPOTargetMet == nil || !*verified.RPOTargetMet {
			t.Fatalf("the run did not preserve its snapshot or measure RPO/RTO: %+v", verified)
		}
		if first, second := <-invocations, <-invocations; first != pointID || second != dependentPoint {
			t.Fatalf("the target agent exercised the VMs out of order: %s %s", first, second)
		}
		failed := compute.NewID()
		start(failed, edited.Revision, session, http.StatusAccepted)
		finished := awaitRun(failed, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
		if finished.Status != "failed" || finished.ActualRTOSeconds != nil || len(finished.Steps) != 3 ||
			finished.Steps[0].Status != "failed" || finished.Steps[0].PointID != newerPoint ||
			finished.Steps[1].Status != "skipped" || finished.Steps[1].JobID != "" ||
			finished.Steps[2].Status != "completed" {
			t.Fatalf("failure did not block only the dependent VM: %+v", finished)
		}
		if first, second := <-invocations, <-invocations; first != newerPoint || second != independentPoint {
			t.Fatalf("unexpected agent calls after dependency failure: %s %s", first, second)
		}

		t.Run("exercise_network", func(t *testing.T) {
			networked := config
			networked.VMs = []jobs.RecoveryPlanVM{member(vm), member(dependentVM, vm)}
			networked.VMs[0].ExerciseNetwork = &backup.ReplicaExerciseNetwork{
				Segment: "test", IPv4: "192.0.2.21/24", ConfigureIPv4: true,
			}
			save(networked, edited.Revision, session, http.StatusBadRequest)
			networked.VMs[1].ExerciseNetwork = &backup.ReplicaExerciseNetwork{Segment: "test", IPv4: "192.0.2.21/24"}
			save(networked, edited.Revision, session, http.StatusBadRequest)
			networked.VMs[1].ExerciseNetwork.IPv4 = "192.0.2.22/24"
			networkPlan := save(networked, edited.Revision, session, http.StatusOK)
			run := compute.NewID()
			start(run, networkPlan.Revision, session, http.StatusConflict)
			exec(`UPDATE host_connections SET last_contact=now(),capabilities=capabilities||'{"vmReplicaNetworkExercise":true}' WHERE id=$1`, target)
			start(run, networkPlan.Revision, session, http.StatusAccepted)
			request(http.MethodPost, path, session, true, payload(compute.NewID(), ""), http.StatusConflict)
			request(http.MethodGet, "/api/v1/recovery/plan-runs/"+run, foreign, false, "", http.StatusNotFound)
			pending := readRun(run)
			if len(pending.Steps) != 2 || pending.NetworkJobID == "" || pending.Steps[0].PointID != newerPoint ||
				pending.Steps[1].PointID != dependentPoint || pending.ActualRPOSeconds != nil {
				t.Fatalf("network start did not reserve the shared job and selected points: %+v", pending)
			}
			runNetwork := func(work context.Context) { queue.Run(work, log, jobs.CheckReplicaNetwork) }
			stopNetwork := startWorker(runNetwork)
			nextJobID := func() string {
				select {
				case id := <-networkJobs:
					return id
				case <-ctx.Done():
					job, _ := queue.Get(context.Background(), organization, pending.NetworkJobID)
					t.Fatalf("the agent did not receive the networked exercise: %+v", job)
					return ""
				}
			}
			if first := nextJobID(); first != pending.NetworkJobID {
				t.Fatalf("worker used a different exercise identifier: %s", first)
			}
			stopNetwork()
			exec(`UPDATE jobs SET status='running',attempts=3,lease_token=gen_random_uuid(),
				lease_until=now()-interval '1 second' WHERE id=$1`, pending.NetworkJobID)
			stopExpired := startWorker(runNetwork)
			expired := await(pending.NetworkJobID, "recovery_required")
			stopExpired()
			if expired.ErrorCode != "vm_replica_check_unknown" {
				t.Fatalf("the lost worker did not leave a recoverable exercise: %+v", expired)
			}
			networked.VMs[0].ExerciseNetwork.IPv4 = "192.0.2.99/24"
			save(networked, networkPlan.Revision, session, http.StatusOK)
			start(run, networkPlan.Revision, session, http.StatusAccepted)
			request(http.MethodPost, "/api/v1/jobs/"+pending.NetworkJobID+"/resume-replica-exercise", session, true, "", http.StatusNoContent)
			networkReady.Store(true)
			defer startWorker(runNetwork)()
			confirmed := awaitRun(run, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
			if confirmed.Status != "completed" || confirmed.NetworkJobID != pending.NetworkJobID || nextJobID() != pending.NetworkJobID ||
				confirmed.Config.VMs[0].ExerciseNetwork.IPv4 != "192.0.2.21/24" ||
				confirmed.ActualRPOSeconds == nil || *confirmed.ActualRPOSeconds != 60 ||
				confirmed.ActualRTOSeconds == nil || *confirmed.ActualRTOSeconds != 8 || len(confirmed.Steps) != 2 ||
				confirmed.Steps[0].AddressVerified == nil || !*confirmed.Steps[0].AddressVerified ||
				confirmed.Steps[1].AddressVerified == nil || !*confirmed.Steps[1].AddressVerified {
				t.Fatalf("networked exercise lost the verified results or its original snapshot: %+v", confirmed)
			}
		})

		t.Run("exercise_across_hosts", func(t *testing.T) {
			relaySecondary := &relayTestAgent{captured: captured, opens: make(chan relayTestOpen, 8), pause: make(chan struct{})}
			release := sync.OnceFunc(func() { close(relaySecondary.pause) })
			defer release()
			secondID, secondStore, secondPoint := compute.NewID(), compute.NewID(), compute.NewID()
			secondHandler, err := agent.Handler(token, secondID, nil, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
				ReplicaExerciseStream: func(ctx context.Context, id string) (net.Conn, error) { return relaySecondary.dial(t, ctx, id) },
			})
			must(err)
			secondNode := httptest.NewUnstartedServer(secondHandler)
			secondNode.TLS = nodeTLS.Clone()
			secondNode.StartTLS()
			defer secondNode.Close()
			second := newHost("Second recovery host", secondNode.URL, secondID, agent.Capabilities{
				VMReplicaRestoreCheck: true, VMReplicaNetworkExercise: true,
				VMDataStores: []backup.LocalBackupStorage{{ID: secondStore, Name: "Secondary volume", CapacityBytes: 2 << 30, FreeBytes: 1 << 30}},
			})
			exec("UPDATE host_connections SET datacenter_id=$2 WHERE id=$1", second, secondary)
			credentials := body(map[string]string{"token": token,
				"tlsCertificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secondNode.Certificate().Raw}))})
			sealed, err := vault.Seal("host:"+second, []byte(credentials))
			must(err)
			exec("INSERT INTO host_credentials(host_id,ciphertext) VALUES ($1,$2)", second, sealed)

			transfer := backup.ReplicaTransferSpec{VMID: dependentVM, PointID: secondPoint, ManifestSHA256: digest}
			receipt := *result.Receipt
			receipt.TransferID, receipt.StoreID, receipt.ReplicaTransferSpec = secondPoint, secondStore, transfer
			confirmed := result
			confirmed.SourcePoint.OperationID, confirmed.Transfer, confirmed.Receipt = secondPoint, transfer, &receipt
			exec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,result,status)
				VALUES ($1,$2,$3,$4,'vm.storage.replicate-peer',$5,$6,'completed')`, secondPoint, organization, actor, source,
				jobs.PeerReplicationRequest{VMID: dependentVM, SourceStoreID: sourceStore, DestinationHostID: second, DestinationStoreID: secondStore}, confirmed)

			var last jobs.RecoveryPlan
			var plans []jobs.RecoveryPlan
			must(json.Unmarshal(request(http.MethodGet, plansPath, session, false, "", http.StatusOK), &plans))
			for _, plan := range plans {
				if plan.ID == planID {
					last = plan
				}
			}
			if last.Revision == "" {
				t.Fatal("the plan is missing from inventory")
			}
			networked := config
			networked.VMs = []jobs.RecoveryPlanVM{member(vm), member(dependentVM, vm)}
			networked.VMs[0].ExerciseNetwork = &backup.ReplicaExerciseNetwork{Segment: "shared", IPv4: "192.0.2.21/24"}
			networked.VMs[1].ExerciseNetwork = &backup.ReplicaExerciseNetwork{Segment: "shared", IPv4: "192.0.2.22/24"}
			networked.VMs[1].DestinationHostID, networked.VMs[1].DestinationStoreID = second, secondStore
			networkPlan := save(networked, last.Revision, session, http.StatusOK)
			run := compute.NewID()
			exec(`UPDATE host_connections SET last_contact=now(),capabilities=capabilities||'{"vmReplicaExerciseParticipant":true}' WHERE id=$1`, target)
			start(run, networkPlan.Revision, session, http.StatusConflict)
			exec(`UPDATE host_connections SET capabilities=capabilities||'{"vmReplicaExerciseParticipant":true}' WHERE id=$1`, second)
			start(run, networkPlan.Revision, session, http.StatusAccepted)
			pending := readRun(run)
			if pending.NetworkJobID == "" || pending.Steps[0].PointID != newerPoint || pending.Steps[1].PointID != secondPoint {
				t.Fatalf("distributed start did not freeze both destinations and points: %+v", pending)
			}
			secondaryPath := catalog + "/" + secondPoint + "/exercises"
			request(http.MethodPost, path, session, true, payload(compute.NewID(), ""), http.StatusConflict)
			request(http.MethodPost, secondaryPath, session, true, payload(compute.NewID(), ""), http.StatusConflict)

			readOpen := func(peer *relayTestAgent, point, address string) {
				t.Helper()
				select {
				case opened := <-peer.opens:
					if opened.id != pending.NetworkJobID || opened.input.VMs[0].PointID != point || opened.input.VMs[0].IPv4 != address {
						t.Fatalf("participant received a mismatched job, point, or address: %+v", opened)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			relaySecondary.drop.Store(true)
			defer startWorker(func(work context.Context) { queue.Run(work, log, jobs.CheckReplicaNetwork) })()
			lost := await(pending.NetworkJobID, "recovery_required")
			readOpen(relayPrimary, newerPoint, "192.0.2.21/24")
			readOpen(relaySecondary, secondPoint, "192.0.2.22/24")
			if lost.ErrorCode != "vm_replica_check_unknown" || (len(lost.Result) != 0 && string(lost.Result) != "null") {
				t.Fatalf("lost connection reported an unconfirmed result: %+v", lost)
			}
			request(http.MethodPost, secondaryPath, session, true, payload(compute.NewID(), ""), http.StatusConflict)
			networked.VMs[1].ExerciseNetwork = &backup.ReplicaExerciseNetwork{Segment: "shared", IPv4: "192.0.2.99/24"}
			changed := save(networked, networkPlan.Revision, session, http.StatusOK)
			start(run, networkPlan.Revision, session, http.StatusAccepted)
			relaySecondary.pauseNext.Store(true)
			request(http.MethodPost, "/api/v1/jobs/"+pending.NetworkJobID+"/resume-replica-exercise", session, true, "", http.StatusNoContent)
			readOpen(relayPrimary, newerPoint, "192.0.2.21/24")
			readOpen(relaySecondary, secondPoint, "192.0.2.22/24")
			readLease := func() time.Time {
				t.Helper()
				var deadline time.Time
				must(db.QueryRow(ctx, "SELECT lease_until FROM jobs WHERE id=$1 AND status='running'", pending.NetworkJobID).Scan(&deadline))
				return deadline
			}
			originalLease := readLease()
			leaseWait, stopLeaseWait := context.WithTimeout(ctx, 19*time.Second)
			defer stopLeaseWait()
			for !readLease().After(originalLease) {
				select {
				case <-leaseWait.Done():
					t.Fatal("management did not renew the lease during the distributed exercise")
				case <-time.After(100 * time.Millisecond):
				}
			}
			release()
			final := awaitRun(run, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
			if final.Status != "completed" || final.ActualRTOSeconds == nil || final.ActualRPOSeconds == nil ||
				final.Steps[0].AddressVerified == nil || !*final.Steps[0].AddressVerified ||
				final.Steps[1].AddressVerified == nil || !*final.Steps[1].AddressVerified ||
				relayPrimary.probed.Load() < 3 || relaySecondary.frames.Load() < 1 ||
				relayPrimary.completed.Load() != 1 || relaySecondary.completed.Load() != 1 {
				t.Fatalf("cross-host exercise did not verify both participants with skewed clocks: %+v", final)
			}

			networked.VMs[0].Application = "/bin/false"
			rejected := save(networked, changed.Revision, session, http.StatusOK)
			badRun := compute.NewID()
			start(badRun, rejected.Revision, session, http.StatusAccepted)
			report := awaitRun(badRun, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
			if report.Status != "failed" || report.ActualRTOSeconds != nil || report.Steps[0].ErrorCode != "backup_check_application_failed" ||
				report.Steps[1].Status != "skipped" || relaySecondary.starts.Load() != 2 {
				t.Fatalf("cross-host dependency started after a failed health check: %+v", report)
			}
			networked.VMs[0].Application = ""
			stopped := save(networked, rejected.Revision, session, http.StatusOK)
			relayPrimary.stopProbe.Store(true)
			stoppedRun := compute.NewID()
			start(stoppedRun, stopped.Revision, session, http.StatusAccepted)
			report = awaitRun(stoppedRun, func(detail jobs.RecoveryPlanRunDetail) bool { return detail.Status != "running" })
			if report.Status != "failed" || report.ActualRTOSeconds != nil || report.Steps[0].ErrorCode != "backup_check_failed" ||
				report.Steps[1].Status != "skipped" || relaySecondary.starts.Load() != 2 {
				t.Fatalf("cross-host dependency started after the first guest stopped: %+v", report)
			}
			request(http.MethodPost, secondaryPath, session, true, payload(compute.NewID(), ""), http.StatusAccepted)
		})
	})

	t.Run("scheduled_recovery_replication", func(t *testing.T) {
		fresh := compute.NewID()
		exec(`UPDATE host_connections SET last_contact=now(),capabilities=capabilities||$2::jsonb WHERE id=$1`,
			source, agent.Capabilities{VMQCOW2ReplicaPeer: true, VMQCOW2Replication: true, VMDataStores: []backup.LocalBackupStorage{
				{ID: sourceStore, Name: "Source scratch", CapacityBytes: 2 << 30, FreeBytes: 1 << 30},
			}})
		exec(`UPDATE host_connections SET last_contact=now(),capabilities=capabilities||'{"vmQcow2ReplicaPeer":true}' WHERE id=$1`, target)
		observed := agent.Resource{Kind: "vm", ExternalID: vm, Name: "Protected VM", ConfigurationRevision: digest, Status: "stopped"}
		exec(`UPDATE host_resources SET observed_state=$3,observed_at=now() WHERE host_id=$1 AND external_id=$2`, source, vm, observed)
		observed.ExternalID, observed.Name = fresh, "First replica VM"
		exec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES ($1,'vm',$2,$3,now())`, source, fresh, observed)

		body := func(value any) string {
			raw, err := json.Marshal(value)
			must(err)
			return string(raw)
		}
		primary := idFrom("SELECT datacenter_id::text FROM host_connections WHERE id=$1", source)
		secondary := idFrom("SELECT datacenter_id::text FROM host_connections WHERE id=$1", target)
		member := func(id string) jobs.RecoveryPlanVM {
			return jobs.RecoveryPlanVM{VMID: id, SourceHostID: source, SourceStoreID: sourceStore,
				DestinationHostID: target, DestinationStoreID: store, RestoreCheckSettings: backup.RestoreCheckSettings{TimeoutSeconds: 240}}
		}
		config := jobs.RecoveryPlanInput{Name: "Scheduled recovery", PrimaryDatacenterID: primary, SecondaryDatacenterID: secondary,
			RPOSeconds: 30, RTOSeconds: 200, VMs: []jobs.RecoveryPlanVM{member(vm), member(fresh)},
			Replication: &jobs.RecoveryPlanReplication{Enabled: true, IntervalMinutes: 2}}
		planID := compute.NewID()
		planPath := "/api/v1/recovery/plans/" + planID
		save := func(revision string, status int) jobs.RecoveryPlan {
			t.Helper()
			result := request(http.MethodPut, planPath, session, true, body(map[string]any{"revision": revision, "config": config}), status)
			var plan jobs.RecoveryPlan
			if status == http.StatusOK {
				must(json.Unmarshal(result, &plan))
			}
			return plan
		}
		schedules := func() map[string]jobs.PeerReplicationPlan {
			t.Helper()
			var rows []jobs.PeerReplicationPlan
			must(json.Unmarshal(request(http.MethodGet, planPath+"/replication", session, false, "", http.StatusOK), &rows))
			byVM := make(map[string]jobs.PeerReplicationPlan)
			for _, row := range rows {
				byVM[row.VMID] = row
			}
			return byVM
		}
		manualPath := "/api/v1/hosts/" + source + "/vms/" + vm + "/peer-replication-plans/" + target + "/" + store
		manual := jobs.PeerReplicationPlanInput{SourceStoreID: sourceStore, LocalReplicationPlanInput: jobs.LocalReplicationPlanInput{
			Enabled: true, IntervalMinutes: 8, RPOMinutes: 10,
		}}
		var direct jobs.PeerReplicationPlan
		must(json.Unmarshal(request(http.MethodPut, manualPath, session, true, body(manual), http.StatusOK), &direct))
		save("", http.StatusConflict)
		request(http.MethodGet, planPath+"/replication", session, false, "", http.StatusNotFound)
		manual.Enabled, manual.Revision = false, direct.Revision
		request(http.MethodPut, manualPath, session, true, body(manual), http.StatusOK)
		plan := save("", http.StatusOK)
		active := schedules()
		if len(active) != 2 || active[vm].ID != direct.ID || active[fresh].ID == "" || active[fresh].LastConfirmed != nil ||
			active[vm].RecoveryPlanID != planID || active[fresh].IntervalMinutes != 2 ||
			active[vm].RecoveryRPOSeconds == nil || *active[vm].RecoveryRPOSeconds != 30 {
			t.Fatalf("the plan did not adopt the paused schedule, configure the first replica or retain the RPO: %+v", active)
		}
		manual.Revision = active[vm].Revision
		request(http.MethodPut, manualPath, session, true, body(manual), http.StatusConflict)
		request(http.MethodGet, planPath+"/replication", foreign, false, "", http.StatusNotFound)
		request(http.MethodPut, "/api/v1/recovery/plans/"+compute.NewID(), session, true,
			body(map[string]any{"config": config}), http.StatusConflict)
		request(http.MethodPost, planPath+"/runs", session, true,
			body(map[string]string{"id": compute.NewID(), "revision": plan.Revision}), http.StatusConflict)

		planner := func(work context.Context) { queue.RunPeerReplicationPlans(work, log) }
		stopA, stopB := startWorker(planner), startWorker(planner)
		var queued map[string]jobs.PeerReplicationPlan
		for {
			queued = schedules()
			if queued[vm].LastJobID != "" && queued[fresh].LastJobID != "" {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("scheduled replication did not reach the queue: %+v", queued)
			case <-time.After(100 * time.Millisecond):
			}
		}
		stopA()
		stopB()
		freshJob, err := queue.Get(ctx, organization, queued[fresh].LastJobID)
		must(err)
		var freshInput struct {
			VMID               string `json:"vmId"`
			DestinationStoreID string `json:"destinationStoreId"`
			BasePointID        string `json:"basePointId"`
		}
		must(json.Unmarshal(freshJob.Request, &freshInput))
		if freshJob.Kind != jobs.ReplicatePeerDisk || freshJob.HostID != source || freshInput.VMID != fresh ||
			freshInput.DestinationStoreID != store || freshInput.BasePointID != "" {
			t.Fatalf("first replica job did not use the saved mapping: %+v", freshJob)
		}
		config.Name = "New description"
		plan = save(plan.Revision, http.StatusOK)
		if same := schedules(); same[fresh].Revision != queued[fresh].Revision || same[fresh].LastJobID != queued[fresh].LastJobID {
			t.Fatalf("an unrelated edit changed an existing schedule: %+v", same)
		}
		config.Replication.IntervalMinutes = 1
		plan = save(plan.Revision, http.StatusOK)
		if changed := schedules(); changed[fresh].Revision == queued[fresh].Revision || changed[fresh].IntervalMinutes != 1 {
			t.Fatalf("the new interval did not update the existing worker schedule: %+v", changed)
		}
		config.Replication.Enabled = false
		exec("DELETE FROM role_permissions WHERE role_id='datacenter-admin' AND permission_id='vms.storage.replicate.peer'")
		save(plan.Revision, http.StatusForbidden)
		exec("INSERT INTO role_permissions(role_id,permission_id) VALUES ('datacenter-admin','vms.storage.replicate.peer')")
		save(plan.Revision, http.StatusOK)
		if rows := schedules(); len(rows) != 0 {
			t.Fatalf("a paused plan still owns schedules: %+v", rows)
		}
		var enabled bool
		must(db.QueryRow(ctx, "SELECT enabled FROM peer_replication_plans WHERE id=$1", active[fresh].ID).Scan(&enabled))
		if enabled {
			t.Fatal("the detached schedule continued running")
		}
	})
}

func testNetworkExerciseReport(input backup.ReplicaNetworkExerciseRequest, captured time.Time) backup.ReplicaNetworkExerciseStatus {
	begin := captured.Add(60 * time.Second)
	group := backup.ReplicaNetworkExerciseStatus{
		State: "completed", StartedAt: begin, FinishedAt: begin.Add(9 * time.Second),
		CleanupCompleted: true, ActualRPOSeconds: backup.RecoverySeconds(captured, begin),
		ActualRTOSeconds: backup.RecoverySeconds(begin, begin.Add(8*time.Second)),
	}
	for i, vm := range input.VMs {
		started := begin.Add(time.Duration(i*5) * time.Second)
		report := &backup.RestoreReport{
			ID: compute.NewID(), RecoveryPointID: vm.PointID, ManifestSHA256: vm.ManifestSHA256, TestVMID: compute.NewID(),
			StartedAt: started, ReadyAt: started.Add(3 * time.Second), FinishedAt: started.Add(4 * time.Second),
			BackupCompleted: true, IntegrityVerified: true, BootVerified: true, GuestAgentVerified: true, RestoreTested: true,
			CleanupCompleted: true, ApplicationHealthStatus: "not-run",
		}
		group.Steps = append(group.Steps, backup.ReplicaNetworkExerciseStep{
			VMID: vm.VMID, PointID: vm.PointID, State: "completed", AddressVerified: true,
			Result: &backup.ReplicaRestoreCheckStatus{RestoreCheckStatus: backup.RestoreCheckStatus{State: "completed", Report: report},
				CapturedAt: captured, ActualRPOSeconds: backup.RecoverySeconds(captured, started),
				ActualRTOSeconds: backup.RecoverySeconds(started, report.ReadyAt)},
		})
	}
	return group
}
