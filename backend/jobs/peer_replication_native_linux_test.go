package jobs_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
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
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestNativePeerReplicationQueue(t *testing.T) {
	dsn, boot := os.Getenv("BBHYPER_TEST_VM_POWER_DB"), os.Getenv("BBHYPER_TEST_PEER_BOOT_SECTOR")
	if dsn == "" || boot == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper host with PostgreSQL, systemd and the serial disk guest")
	}
	ctx, stop := context.WithTimeout(t.Context(), 145*time.Second)
	defer stop()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) string {
		t.Helper()
		body, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, body)
		}
		return strings.TrimSpace(string(body))
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(migrations.Apply(ctx, db, log))
	requireID := func(query string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, query, args...).Scan(&id))
		return id
	}
	execute := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, query, args...)
		must(err)
	}
	scratch := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Peer replica guest",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	mountStore := func(label string) string {
		t.Helper()
		file := filepath.Join(scratch, label+".img")
		mount := filepath.Join("/mnt/bbhyper-backup-volumes", "test-peer-"+vm.ID[:8]+"-"+label)
		run("truncate", "-s", "2G", file)
		run("mkfs.ext4", "-F", "-q", file)
		must(os.MkdirAll(mount, 0700))
		run("mount", "-o", "loop", file, mount)
		t.Cleanup(func() {
			if output, err := exec.Command("umount", mount).CombinedOutput(); err != nil {
				t.Errorf("unmount %s: %v: %s", mount, err, output)
				return
			}
			_ = os.Remove(mount)
		})
		return mount
	}
	diskMount, stageMount, targetMount := mountStore("disk"), mountStore("stage"), mountStore("target")
	stores, err := backup.VMDataStoreChoices(ctx)
	must(err)
	store := func(mount string) backup.LocalBackupStorage {
		t.Helper()
		for _, candidate := range stores {
			if candidate.Name == filepath.Base(mount) {
				return candidate
			}
		}
		t.Fatalf("mounted store missing: %s", mount)
		return backup.LocalBackupStorage{}
	}
	vm.SystemDiskStorageID = store(diskMount).ID
	stage, target := store(stageMount), store(targetMount)
	must(compute.ProvisionMountedSystemDisk(ctx, vm))
	must(compute.Save(compute.DefinitionsDir, vm))
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		_ = os.Remove(filepath.Join(compute.DefinitionsDir, vm.ID+".json"))
	})
	diskFiles, err := filepath.Glob(filepath.Join(diskMount, storage.LocalVMSystemDirectory, "*.qcow2"))
	must(err)
	if len(diskFiles) != 1 {
		t.Fatalf("expected one mounted system disk, got %v", diskFiles)
	}
	run("qemu-io", "-f", "qcow2", "-c", "write -s "+boot+" 0 512", diskFiles[0])
	seed := make([]byte, 2<<20)
	_, err = rand.Read(seed)
	must(err)
	seedPath := filepath.Join(scratch, "unchanged.raw")
	must(os.WriteFile(seedPath, seed, 0600))
	run("qemu-io", "-f", "qcow2", "-c", "write -s "+seedPath+" 4M 2M", diskFiles[0])
	run("systemctl", "start", "--no-block", unit)
	var serial net.Conn
	for serial == nil {
		serial, err = (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", compute.SerialSocketPath(vm.ID))
		if err != nil {
			select {
			case <-ctx.Done():
				t.Fatalf("open serial: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	defer serial.Close()
	must(serial.SetDeadline(time.Now().Add(20 * time.Second)))
	var ready [1]byte
	_, err = io.ReadFull(serial, ready[:])
	must(err)
	if ready[0] != 'B' {
		t.Fatalf("unexpected guest serial marker: %q", ready)
	}
	writeGuest := func(value byte) {
		t.Helper()
		must(serial.SetDeadline(time.Now().Add(5 * time.Second)))
		_, err := serial.Write([]byte{value})
		must(err)
		var reply [1]byte
		_, err = io.ReadFull(serial, reply[:])
		must(err)
		if reply[0] != value {
			t.Fatalf("guest write did not finish: %q", reply)
		}
	}
	pid := run("systemctl", "show", "--property=MainPID", "--value", unit)
	if pid == "0" {
		t.Fatal("QEMU process was not active")
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	must(err)
	controller := &tls.Certificate{Certificate: [][]byte{certificate}, PrivateKey: private}
	baseTLS, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}))
	must(err)
	vault, err := secrets.New(bytes.Repeat([]byte{6}, 32))
	must(err)
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	organization := requireID("INSERT INTO organizations(name) VALUES ('Replica sites') RETURNING id::text")
	actor := auth.User{OrganizationID: organization, ID: requireID(`INSERT INTO users(organization_id,email,password_hash)
		VALUES ($1,$2,'test') RETURNING id::text`, organization, vm.ID+"@example.org"),
		Permissions: []string{jobs.ReplicatePeerDiskPermission}}
	execute(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id)
		VALUES ($1,'datacenter-admin','organization',$2)`, actor.ID, organization)
	var cut atomic.Bool
	registered := func(org, siteName string, choices []backup.LocalBackupStorage, capture bool) string {
		t.Helper()
		id := compute.NewID()
		peer, err := agent.NewISOPeer(baseTLS.ClientCAs)
		must(err)
		caps := agent.Capabilities{VMCreate: true, VMDataDisks: true, VMDataStores: choices,
			VMQCOW2Replication: true, VMLiveQCOW2Replication: capture, VMQCOW2ReplicaPeer: true}
		native := agent.NativeOperations{ISOPeer: peer}
		if capture {
			native.ReplicateLocalDisk = (agent.Linux{}).ReplicateLocalDisk
		}
		handler, err := agent.Handler(token, id, func(context.Context) (agent.Snapshot, error) {
			return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: id, Hostname: "replica", Version: "ci", Kernel: "6.12", Capabilities: caps,
				Resources: []agent.Resource{{Kind: "host", ExternalID: id, Name: "Peer", Node: "replica", Status: "online"}}}, nil
		}, nil, nil, nil, nil, nil, nil, nil, native)
		must(err)
		secured := peer.Handler(handler)
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if capture && strings.HasPrefix(r.URL.Path, "/v1/replica-peer/") && cut.CompareAndSwap(true, false) {
				secured.ServeHTTP(&cutReplicaResponse{ResponseWriter: w}, r)
				return
			}
			secured.ServeHTTP(w, r)
		}))
		server.TLS = peer.TLS(baseTLS)
		server.StartTLS()
		t.Cleanup(server.Close)
		host := requireID(`WITH site AS (INSERT INTO datacenters(organization_id,name) VALUES ($1,$2) RETURNING id)
			INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,
				hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			SELECT $1,id,$3,$2,$4,'replica','1','6.12',$5,'reachable',now(),now() FROM site RETURNING host_connections.id::text`,
			org, siteName, id, server.URL, caps)
		credentials, err := json.Marshal(map[string]string{"token": token,
			"tlsCertificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))})
		must(err)
		cipher, err := vault.Seal("host:"+host, credentials)
		must(err)
		execute("INSERT INTO host_credentials(host_id,ciphertext) VALUES ($1,$2)", host, cipher)
		return host
	}
	sourceHost := registered(organization, "Replica primary", []backup.LocalBackupStorage{store(diskMount), stage}, true)
	targetHost := registered(organization, "Replica secondary", []backup.LocalBackupStorage{target}, false)
	foreignOrg := requireID("INSERT INTO organizations(name) VALUES ('Other replica sites') RETURNING id::text")
	foreignHost := registered(foreignOrg, "Foreign site", []backup.LocalBackupStorage{target}, false)
	execute(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES ($1,'vm',$2,$3,now())`,
		sourceHost, vm.ID, agent.Resource{Kind: "vm", ExternalID: vm.ID, Name: vm.Name, Status: "running",
			QCOW2LiveEligible: true, ConfigurationRevision: vm.Revision(), SystemDiskStorageID: vm.SystemDiskStorageID})
	nodes := inventory.New(db, vault, controller, time.Hour)
	var captureCalls atomic.Int32
	service := func() *jobs.Service {
		return jobs.New(db, vault, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
			ReplicateLocalDisk: func(work context.Context, org, host, id string, input compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error) {
				captureCalls.Add(1)
				return nodes.ReplicateLocalDisk(work, org, host, id, input)
			},
			CopyReplicaPoint: nodes.CopyReplicaPoint,
		})
	}
	queue := service()
	input := jobs.PeerReplicationRequest{VMID: vm.ID, Revision: vm.Revision(), SourceStoreID: stage.ID,
		DestinationHostID: targetHost, DestinationStoreID: target.ID, Live: true}
	foreign := input
	foreign.DestinationHostID = foreignHost
	var failure agent.VMError
	if _, err := queue.SubmitPeerReplication(ctx, actor, sourceHost, compute.NewID(), foreign); !errors.As(err, &failure) ||
		failure.Code != "replica_transfer_target_unavailable" {
		t.Fatalf("cross-organization target was not rejected: %v", err)
	}
	noPermission := actor
	noPermission.Permissions = []string{jobs.ReplicateLocalDiskPermission}
	if _, err := queue.SubmitPeerReplication(ctx, noPermission, sourceHost, compute.NewID(), input); !errors.As(err, &failure) ||
		failure.Code != "vm_peer_replication_permission_revoked" {
		t.Fatalf("local replication permission authorized transfer: %v", err)
	}
	submit := func() jobs.Job {
		t.Helper()
		job, err := queue.SubmitPeerReplication(ctx, actor, sourceHost, compute.NewID(), input)
		must(err)
		return job
	}
	startWorker := func(queue *jobs.Service) func() {
		work, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); queue.Run(work, log, jobs.ReplicatePeerDisk) }()
		stop := func() { cancel(); <-done }
		t.Cleanup(stop)
		return stop
	}
	waitFor := func(id, status string) jobs.Detail {
		t.Helper()
		for {
			job, err := queue.Get(ctx, organization, id)
			must(err)
			if job.Status == status {
				return job
			}
			if job.Status == "failed" || job.Status == "recovery_required" {
				t.Fatalf("job ended before %s: %+v", status, job)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("job remained %s waiting for %s: %+v", job.Status, status, job)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	decode := func(job jobs.Detail) jobs.PeerReplicationResult {
		t.Helper()
		var result jobs.PeerReplicationResult
		must(json.Unmarshal(job.Result, &result))
		return result
	}
	writeGuest(42)
	first := submit()
	if replay, err := queue.SubmitPeerReplication(ctx, actor, sourceHost, first.ID, input); err != nil || replay.ID != first.ID {
		t.Fatalf("replayed submission changed the job: %s %v", replay.ID, err)
	}
	if _, err := queue.SubmitPeerReplication(ctx, actor, sourceHost, compute.NewID(), input); !errors.Is(err, jobs.ErrPowerBusy) {
		t.Fatalf("duplicate job was not blocked: %v", err)
	}
	stopWorker := startWorker(queue)
	full := decode(waitFor(first.ID, "completed"))
	if full.Receipt == nil || !full.Receipt.Live || full.Receipt.BasePointID != "" || full.Receipt.StoreID != target.ID {
		t.Fatalf("unexpected full receipt: %+v", full)
	}
	writeGuest(0)
	cut.Store(true)
	second := submit()
	checkpoint := decode(waitFor(second.ID, "retrying"))
	stopWorker()
	if checkpoint.Receipt != nil || checkpoint.Transfer.BasePointID != first.ID || checkpoint.SourcePoint.OperationID != second.ID {
		t.Fatalf("interrupted transfer lost its capture or falsely confirmed it: %+v", checkpoint)
	}
	last, err := queue.LatestPeerReplicationPoint(ctx, organization, sourceHost, vm.ID, targetHost, target.ID)
	must(err)
	if last == nil || last.Receipt.PointID != first.ID || last.ActualRPOSeconds == nil {
		t.Fatalf("unfinished point advanced observed RPO: %+v", last)
	}
	calls := captureCalls.Load()
	queue = service()
	execute("UPDATE jobs SET available_at=now() WHERE id=$1", second.ID)
	stopWorker = startWorker(queue)
	incremental := decode(waitFor(second.ID, "completed"))
	stopWorker()
	if captureCalls.Load() != calls || incremental.Receipt == nil || incremental.Receipt.BasePointID != first.ID ||
		incremental.Receipt.BytesReceived >= full.Receipt.BytesReceived || incremental.SourcePoint.ManifestSHA256 != checkpoint.SourcePoint.ManifestSHA256 {
		t.Fatalf("worker restart failed to reuse the sealed incremental point: full=%+v delta=%+v", full, incremental)
	}
	last, err = queue.LatestPeerReplicationPoint(ctx, organization, sourceHost, vm.ID, targetHost, target.ID)
	must(err)
	if last == nil || last.Receipt.PointID != second.ID || last.ActualRPOSeconds == nil || *last.ActualRPOSeconds < 0 {
		t.Fatalf("verified new point did not advance observed RPO: %+v", last)
	}
	repository, _, err := backup.OpenLocalDiskReplica(ctx, target.ID, vm.ID, full.SourcePoint.ReplicaID, false)
	must(err)
	defer repository.Close()
	for _, check := range []struct {
		result jobs.PeerReplicationResult
		value  byte
	}{{full, 42}, {incremental, 0}} {
		file := filepath.Join(scratch, check.result.SourcePoint.OperationID+".qcow2")
		_, err := compute.RestoreLocalQCOW2ReplicaDisk(ctx, repository, vm.ID, check.result.Receipt.PointID,
			check.result.Receipt.ManifestSHA256, "", file)
		must(err)
		run("qemu-io", "-r", "-f", "qcow2", "-c", fmt.Sprintf("read -P %d -l 1 4096 512", check.value), file)
	}
	revoked := submit()
	execute("DELETE FROM role_assignments WHERE user_id=$1 AND role_id='datacenter-admin'", actor.ID)
	stopWorker = startWorker(queue)
	refused := waitFor(revoked.ID, "failed")
	stopWorker()
	if refused.ErrorCode != "vm_peer_replication_permission_revoked" || captureCalls.Load() != calls {
		t.Fatalf("queued operation ran after revocation: %+v", refused)
	}
	execute(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id)
		VALUES ($1,'datacenter-admin','organization',$2)`, actor.ID, organization)
	targetPoint := filepath.Join(targetMount, ".bbhyper-disk-replicas", vm.ID, full.SourcePoint.ReplicaID, second.ID)
	must(os.Rename(targetPoint, targetPoint+".unavailable"))
	writeGuest(19)
	third := submit()
	stopWorker = startWorker(queue)
	fallbackJob := waitFor(third.ID, "completed")
	stopWorker()
	fallback := decode(fallbackJob)
	if fallback.Receipt == nil || fallback.Receipt.BasePointID != "" || fallback.Transfer.BasePointID != "" ||
		fallback.Receipt.ManifestSHA256 != fallback.SourcePoint.ManifestSHA256 ||
		!slices.ContainsFunc(fallbackJob.Events, func(event jobs.Event) bool { return event.Detail == "vm_peer_replication_full_transfer" }) {
		t.Fatalf("missing destination base did not fall back to the same full point: %+v", fallbackJob)
	}
	if after := run("systemctl", "show", "--property=MainPID", "--value", unit); after != pid {
		t.Fatalf("live replication changed QEMU process %s to %s", pid, after)
	}
	t.Logf("live peer replication verified through the queue: full %d B, incremental %d B, stable QEMU PID %s",
		full.Receipt.BytesReceived, incremental.Receipt.BytesReceived, pid)

	planInput := jobs.PeerReplicationPlanInput{
		LocalReplicationPlanInput: jobs.LocalReplicationPlanInput{Enabled: true, IntervalMinutes: 10, RPOMinutes: 2},
		SourceStoreID:             stage.ID,
	}
	savePlan := func(input jobs.PeerReplicationPlanInput) jobs.PeerReplicationPlan {
		t.Helper()
		plan, err := queue.SavePeerReplicationPlan(ctx, actor, sourceHost, vm.ID, targetHost, target.ID, input)
		must(err)
		return plan
	}
	plan := savePlan(planInput)
	if plan.LastConfirmed == nil || plan.LastConfirmed.Receipt.PointID != third.ID ||
		plan.RPOTargetMet == nil || !*plan.RPOTargetMet {
		t.Fatalf("plan did not use the already confirmed destination point: %+v", plan)
	}
	if _, err := queue.PeerReplicationPlans(ctx, foreignOrg, sourceHost, vm.ID); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatalf("another organization could read the source plan: %v", err)
	}
	if _, err := queue.SavePeerReplicationPlan(ctx, actor, sourceHost, vm.ID, foreignHost, target.ID, planInput); !errors.As(err, &failure) ||
		failure.Code != "replica_transfer_target_unavailable" {
		t.Fatalf("cross-organization plan target was not rejected: %v", err)
	}
	schedule := func(predicate func(jobs.PeerReplicationPlan) bool) jobs.PeerReplicationPlan {
		t.Helper()
		work, cancel := context.WithCancel(ctx)
		defer cancel()
		first, second := make(chan struct{}), make(chan struct{})
		go func() { defer close(first); service().RunPeerReplicationPlans(work, log) }()
		go func() { defer close(second); service().RunPeerReplicationPlans(work, log) }()
		defer func() { cancel(); <-first; <-second }()
		for {
			plans, err := queue.PeerReplicationPlans(ctx, organization, sourceHost, vm.ID)
			must(err)
			if len(plans) == 1 && predicate(plans[0]) {
				return plans[0]
			}
			select {
			case <-ctx.Done():
				t.Fatalf("unexpected plan state: %+v", plans)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	setDue := func() {
		execute("UPDATE peer_replication_plans SET next_run_at=now(),available_at=now() WHERE id=$1", plan.ID)
		execute("UPDATE host_connections SET last_contact=now() WHERE id IN ($1,$2)", sourceHost, targetHost)
		execute("UPDATE host_resources SET observed_at=now() WHERE host_id=$1 AND external_id=$2", sourceHost, vm.ID)
	}
	setDue()
	waiting := schedule(func(plan jobs.PeerReplicationPlan) bool { return plan.LastOutcome == compute.LocalReplicationNeedsStop })
	if waiting.LastJobID != "" || !waiting.AvailableAt.After(waiting.NextRunAt) {
		t.Fatalf("plan did not defer the running guest: %+v", waiting)
	}
	planInput = waiting.PeerReplicationPlanInput
	planInput.AllowLive = true
	plan = savePlan(planInput)
	setDue()
	execute("UPDATE host_connections SET last_contact=now()-interval '3 minutes' WHERE id=$1", targetHost)
	schedule(func(plan jobs.PeerReplicationPlan) bool {
		return plan.LastOutcome == "replica_transfer_target_unavailable"
	})
	setDue()
	queued := schedule(func(plan jobs.PeerReplicationPlan) bool { return plan.LastStatus == "queued" })
	var scheduledCount int
	must(db.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE request->>'planId'=$1", plan.ID).Scan(&scheduledCount))
	if scheduledCount != 1 || !queued.NextRunAt.After(time.Now()) {
		t.Fatalf("concurrent schedulers did not enqueue one recurring job: %d, %+v", scheduledCount, queued)
	}
	execute("UPDATE host_connections SET status='unreachable' WHERE id=$1", targetHost)
	pause := queued.PeerReplicationPlanInput
	pause.Enabled = false
	paused := savePlan(pause)
	if _, err := queue.SavePeerReplicationPlan(ctx, actor, sourceHost, vm.ID, targetHost, target.ID, pause); !errors.Is(err, jobs.ErrConflict) {
		t.Fatalf("stale plan revision overwrote the pause: %v", err)
	}
	calls = captureCalls.Load()
	stopWorker = startWorker(queue)
	canceled := waitFor(queued.LastJobID, "failed")
	stopWorker()
	if canceled.ErrorCode != "vm_replication_plan_changed" || captureCalls.Load() != calls {
		t.Fatalf("paused plan captured a point: %+v", canceled)
	}
	execute("UPDATE host_connections SET status='reachable' WHERE id=$1", targetHost)
	planInput = paused.PeerReplicationPlanInput
	planInput.Enabled = true
	plan = savePlan(planInput)
	setDue()
	running := schedule(func(plan jobs.PeerReplicationPlan) bool { return plan.LastStatus == "queued" })
	writeGuest(57)
	stopWorker = startWorker(queue)
	scheduled := decode(waitFor(running.LastJobID, "completed"))
	stopWorker()
	if scheduled.Receipt == nil || !scheduled.Receipt.Live || scheduled.Receipt.BasePointID != third.ID {
		t.Fatalf("scheduled transfer did not extend the live destination replica: %+v", scheduled)
	}
	plans, err := queue.PeerReplicationPlans(ctx, organization, sourceHost, vm.ID)
	must(err)
	if len(plans) != 1 || plans[0].LastConfirmed == nil || plans[0].LastConfirmed.Receipt.PointID != running.LastJobID ||
		plans[0].LastConfirmed.ActualRPOSeconds == nil || plans[0].RPOTargetMet == nil || !*plans[0].RPOTargetMet {
		t.Fatalf("plan did not report the scheduled confirmation and its measured RPO: %+v", plans)
	}
	execute("DELETE FROM role_assignments WHERE user_id=$1 AND role_id='datacenter-admin'", actor.ID)
	setDue()
	disabled := schedule(func(plan jobs.PeerReplicationPlan) bool { return !plan.Enabled })
	if disabled.LastOutcome != "vm_peer_replication_permission_revoked" || disabled.LastJobID != running.LastJobID {
		t.Fatalf("the revoked owner could still schedule work: %+v", disabled)
	}
	t.Logf("peer plan scheduled one live incremental transfer to the second agent, verified RPO, stale contact, pause and revocation")
}

type cutReplicaResponse struct{ http.ResponseWriter }

func (w *cutReplicaResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *cutReplicaResponse) Write(data []byte) (int, error) {
	_, _ = w.ResponseWriter.Write(data[:min(len(data), 64)])
	_ = http.NewResponseController(w).Flush()
	panic(http.ErrAbortHandler)
}
