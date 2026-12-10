//go:build linux

package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestNativeLocalReplicationQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if os.Getenv("BBHYPER_TEST_REPLICATION_HOST") != "1" || dsn == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper host with OpenZFS, systemd and PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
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
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	id := func(query string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	run := func(executable string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, executable, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", executable, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	sourceVM, fileVM := compute.NewID(), compute.NewID()
	scratch := t.TempDir()
	pool := func(suffix string) (string, string) {
		t.Helper()
		name := "bbh-replica-test-" + sourceVM[:8] + "-" + suffix
		disk := filepath.Join(scratch, suffix)
		must(os.WriteFile(disk, nil, 0600))
		must(os.Truncate(disk, 256<<20))
		run("zpool", "create", "-o", "cachefile=none", "-m", "none", name, disk)
		t.Cleanup(func() {
			if output, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
				t.Errorf("remove disposable pool %s: %v: %s", name, err, output)
			}
		})
		return name, run("zpool", "get", "-Hp", "-o", "value", "guid", name)
	}
	sourcePool, sourceGUID := pool("source")
	_, targetGUID := pool("target")
	source := sourcePool + "/bbhyper-vm-" + sourceVM
	run("zfs", "create", "-s", "-V", "1G", "-b", "16K", "-o", "volmode=dev",
		"-o", "org.bbhyper:vm-disk="+sourceVM, source)
	ref := storage.VMVolumeRef{PoolGUID: sourceGUID, VolumeGUID: run("zfs", "get", "-Hp", "-o", "value", "guid", source)}
	definition := compute.Definition{Version: compute.ZFSVolumeVersion, ID: sourceVM, Name: "Local replication fixture",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, ZFSVolume: ref}
	must(compute.Save(compute.DefinitionsDir, definition))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(compute.DefinitionsDir, sourceVM+".json")) })

	org := id("INSERT INTO organizations(name) VALUES ('Replica test') RETURNING id::text")
	other := id("INSERT INTO organizations(name) VALUES ('Other replica test') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: id(`INSERT INTO users(organization_id,email,password_hash)
		VALUES ($1,$2,'test') RETURNING id::text`, org, org+"@example.org")}
	site := id("INSERT INTO datacenters(organization_id,name) VALUES ($1,'Replica test') RETURNING id::text", org)
	zfs := storage.WithVMVolumeCapacity(ctx, storage.ObserveZFS(ctx))
	if zfs.State != "available" || !zfs.Datasets || !compute.LocalReplicationReady() {
		t.Fatalf("local replication runtime not available: %+v", zfs)
	}
	host := id(`INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'Replica host','https://fixture.invalid','fixture','1','6.12',
		$3,'reachable',now(),now()) RETURNING id::text`, org, site, agent.Capabilities{ZFS: &zfs, VMLocalReplication: true})
	var observedBytes int64 = 1 << 30
	observed := agent.Resource{Kind: "vm", ExternalID: sourceVM, Name: definition.Name, Status: "stopped",
		TotalDisk: &observedBytes, ConfigurationRevision: definition.Revision(), SystemDiskZFSPoolGUID: sourceGUID}
	id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES
		($1,'vm',$2,$3,now()) RETURNING id::text`, host, sourceVM, observed)
	service := &Service{db: db, replicateLocalDisk: func(ctx context.Context, organization, target, job string, input compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error) {
		if organization != org || target != host || (input.VMID != sourceVM && input.VMID != fileVM) {
			t.Fatal("replication was sent to a different host or VM")
		}
		return (agent.Linux{}).ReplicateLocalDisk(ctx, job, input)
	}}
	input := LocalReplicationRequest{VMID: sourceVM, Revision: definition.Revision(), DestinationPoolGUID: targetGUID}
	first, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), input)
	must(err)
	if _, err := service.SubmitLocalReplication(ctx, actor, host, first.ID, input); err != nil {
		t.Fatalf("resubmitting the same request failed: %v", err)
	}
	if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), input); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("a simultaneous operation was allowed onto the same VM: %v", err)
	}
	awaitResult := func(jobID string) json.RawMessage {
		t.Helper()
		for {
			claimed, lease, err := service.claim(ctx, ReplicateLocalDisk)
			must(err)
			if claimed.ID != jobID {
				t.Fatalf("claimed incorrect job %s, expected %s", claimed.ID, jobID)
			}
			must(service.execute(ctx, claimed, lease))
			job, err := service.Get(ctx, org, jobID)
			must(err)
			if job.Status == "completed" {
				return job.Result
			}
			if job.Status != "queued" || job.Phase != localReplicationOnHost {
				t.Fatalf("replica job didn't finish or wait on host: %+v\n%s", job,
					run("journalctl", "--no-pager", "-u", "bbhyper-vm-local-replication@"+jobID+".service"))
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(800 * time.Millisecond):
			}
			// Force the fixture's next poll without changing the persistent phase.
			_, err = db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1", jobID)
			must(err)
		}
	}
	await := func(jobID string) storage.LocalVMReplicaPoint {
		t.Helper()
		var point storage.LocalVMReplicaPoint
		must(json.Unmarshal(awaitResult(jobID), &point))
		return point
	}
	full := await(first.ID)
	second, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), input)
	must(err)
	delta := await(second.ID)
	if full.Incremental || !delta.Incremental || full.ReplicaID != delta.ReplicaID ||
		full.VolumeGUID != delta.VolumeGUID || full.SnapshotGUID == delta.SnapshotGUID {
		t.Fatalf("new job didn't continue from the verified replica: %+v %+v", full, delta)
	}
	history, err := service.LocalReplicationHistory(ctx, other, host, sourceVM)
	must(err)
	if len(history) != 0 {
		t.Fatal("foreign organization received replication history")
	}
	t.Log("BBHYPER_LOCAL_REPLICATION_QUEUE completed a full and incremental job through PostgreSQL, agent dispatch and systemd")

	execute := func(sql string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, sql, args...)
		must(err)
	}
	execute(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id)
		VALUES ($1,'storage-admin','organization',$2)`, actor.ID, org)
	settings := LocalReplicationPlanInput{Enabled: true, IntervalMinutes: 45, RPOMinutes: 60}
	plan, err := service.SaveLocalReplicationPlan(ctx, actor, host, sourceVM, targetGUID, settings)
	must(err)
	if plan.ActualRPOSeconds == nil || plan.RPOTargetMet == nil || !*plan.RPOTargetMet || plan.LastSnapshotAt == nil {
		t.Fatalf("plan did not count the verified manual point toward RPO: %+v", plan)
	}
	planState := func() LocalReplicationPlan {
		t.Helper()
		plans, err := service.LocalReplicationPlans(ctx, org, host, sourceVM)
		must(err)
		if len(plans) != 1 || plans[0].ID != plan.ID {
			t.Fatalf("unexpected replication plans: %+v", plans)
		}
		return plans[0]
	}
	schedule := func() bool {
		t.Helper()
		done, err := service.startLocalReplicationPlan(ctx)
		must(err)
		return done
	}
	type scheduled struct {
		started bool
		err     error
	}
	results := make(chan scheduled, 2)
	for range 2 {
		go func() {
			started, err := service.startLocalReplicationPlan(ctx)
			results <- scheduled{started, err}
		}()
	}
	var starts int
	for range 2 {
		result := <-results
		must(result.err)
		if result.started {
			starts++
		}
	}
	queued := planState()
	if starts != 1 || queued.LastJobID == "" || queued.LastStatus != "queued" || queued.NextRunAt.Before(time.Now().Add(44*time.Minute)) {
		t.Fatalf("two schedulers failed to queue just one plan run: starts=%d %+v", starts, queued)
	}
	scheduledPoint := await(queued.LastJobID)
	if !scheduledPoint.Incremental || scheduledPoint.VolumeGUID != full.VolumeGUID || scheduledPoint.SnapshotGUID == delta.SnapshotGUID {
		t.Fatalf("scheduled run failed to advance the existing replica: %+v", scheduledPoint)
	}
	execute(`UPDATE jobs SET result=jsonb_set(result,'{capturedAt}',to_jsonb(now()-interval '2 hours')) WHERE id=$1`, queued.LastJobID)
	if overdue := planState(); overdue.ActualRPOSeconds == nil || *overdue.ActualRPOSeconds < 7200 ||
		overdue.RPOTargetMet == nil || *overdue.RPOTargetMet {
		t.Fatalf("an overdue capture was reported within the target: %+v", overdue)
	}
	forceDue := func() {
		t.Helper()
		execute("UPDATE local_replication_plans SET available_at=now(),next_run_at=now() WHERE id=$1", plan.ID)
	}
	forceDue()
	if !schedule() {
		t.Fatal("enabled plan was not due in the fixture")
	}
	queued = planState()
	if queued.LastStatus != "queued" {
		t.Fatalf("unexpected pending plan run: %+v", queued)
	}
	settings.Revision, settings.Enabled = queued.Revision, false
	paused, err := service.SaveLocalReplicationPlan(ctx, actor, host, sourceVM, targetGUID, settings)
	must(err)
	if paused.Enabled {
		t.Fatal("plan did not pause")
	}
	job, lease, err := service.claim(ctx, ReplicateLocalDisk)
	must(err)
	must(service.execute(ctx, job, lease))
	jobDetail, err := service.Get(ctx, org, queued.LastJobID)
	must(err)
	if jobDetail.Status != "failed" || jobDetail.ErrorCode != localReplicationPlanChanged {
		t.Fatalf("a pending job ran after its plan was paused: %+v", jobDetail)
	}
	forceDue()
	if schedule() {
		t.Fatal("paused plan was scheduled")
	}
	settings.Revision, settings.Enabled = paused.Revision, true
	_, err = service.SaveLocalReplicationPlan(ctx, actor, host, sourceVM, targetGUID, settings)
	must(err)
	execute("DELETE FROM role_assignments WHERE user_id=$1 AND role_id='storage-admin'", actor.ID)
	if !schedule() {
		t.Fatal("scheduler did not evaluate a plan with revoked access")
	}
	if revoked := planState(); revoked.Enabled || revoked.LastOutcome != localReplicationRevoked {
		t.Fatalf("plan remained active after its owner lost permission: %+v", revoked)
	}
	t.Log("BBHYPER_LOCAL_REPLICATION_PLAN scheduled one incremental run, measured RPO, and stopped on pause and revoked permission")

	t.Run("QCOW2", func(t *testing.T) {
		mountStore := func(label string) string {
			t.Helper()
			file := filepath.Join(scratch, label+".img")
			mount := "/mnt/bbhyper-backup-volumes/replica-" + fileVM[:8] + "-" + label
			run("truncate", "-s", "2G", file)
			run("mkfs.ext4", "-F", "-q", file)
			must(os.Mkdir(mount, 0700))
			t.Cleanup(func() { _ = os.Remove(mount) })
			run("mount", "-o", "loop", file, mount)
			t.Cleanup(func() {
				if output, err := exec.Command("umount", mount).CombinedOutput(); err != nil {
					t.Errorf("unmount %s: %v: %s", mount, err, output)
				}
			})
			return mount
		}
		sourceMount, targetMount := mountStore("source"), mountStore("target")
		stores, err := backup.VMDataStoreChoices(ctx)
		must(err)
		storeID := func(mount string) string {
			t.Helper()
			for _, store := range stores {
				if store.Name == filepath.Base(mount) {
					return store.ID
				}
			}
			t.Fatalf("mounted store is unavailable: %s", mount)
			return ""
		}
		sourceStore, targetStore := storeID(sourceMount), storeID(targetMount)
		vm := compute.Definition{Version: compute.Version, ID: fileVM, Name: "QCOW2 replica fixture",
			VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, SystemDiskStorageID: sourceStore}
		must(compute.ProvisionMountedSystemDisk(ctx, vm))
		must(compute.Save(compute.DefinitionsDir, vm))
		t.Cleanup(func() { _ = os.Remove(filepath.Join(compute.DefinitionsDir, fileVM+".json")) })
		systemStore := filepath.Join(sourceMount, storage.LocalVMSystemDirectory)
		files, err := filepath.Glob(filepath.Join(systemStore, "*.qcow2"))
		must(err)
		if len(files) != 1 {
			t.Fatalf("expected one mounted system disk, got %v", files)
		}
		updateInventory := func(available []backup.LocalBackupStorage) {
			t.Helper()
			execute(`UPDATE host_connections SET capabilities=$2 WHERE id=$1`, host, agent.Capabilities{
				VMCreate: true, VMDataDisks: true, VMMountedSystemDisk: len(available) > 0,
				VMDataStores: available, VMQCOW2Replication: true, VMLiveQCOW2Replication: true})
		}
		updateInventory(stores)
		observation := agent.Resource{Kind: "vm", ExternalID: fileVM, Name: vm.Name, Status: "running",
			TotalDisk: &observedBytes, ConfigurationRevision: vm.Revision(), SystemDiskStorageID: sourceStore,
			QCOW2LiveEligible: true}
		resource := id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES
			($1,'vm',$2,$3,now()) RETURNING id::text`, host, fileVM, observation)
		request := LocalReplicationRequest{VMID: fileVM, Revision: vm.Revision(), DestinationStoreID: targetStore}
		var reason agent.VMError
		if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), request); !errors.As(err, &reason) || reason.Code != compute.LocalReplicationNeedsStop {
			t.Fatalf("running QCOW2 guest was eligible: %v", err)
		}
		observation.Status = "stopped"
		execute("UPDATE host_resources SET observed_state=$2 WHERE id=$1", resource, observation)
		unsafe := request
		unsafe.DestinationStoreID = sourceStore
		if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), unsafe); !errors.As(err, &reason) || reason.Code != compute.LocalReplicationStore {
			t.Fatalf("source datastore was an eligible destination: %v", err)
		}
		queue := func(jobID string) Job {
			t.Helper()
			job, err := service.SubmitLocalReplication(ctx, actor, host, jobID, request)
			must(err)
			return job
		}
		point := func(jobID string) compute.LocalQCOW2ReplicaPoint {
			t.Helper()
			var value compute.LocalQCOW2ReplicaPoint
			must(json.Unmarshal(awaitResult(jobID), &value))
			return value
		}
		job := queue(compute.NewID())
		if replay := queue(job.ID); replay.ID != job.ID {
			t.Fatalf("job replay returned %s instead of %s", replay.ID, job.ID)
		}
		initial := point(job.ID)
		run("qemu-io", "-f", "qcow2", "-c", "write -P 97 24M 64k", files[0])
		incremental := point(queue(compute.NewID()).ID)
		if initial.ReplicaID != incremental.ReplicaID || initial.FullDisks != 1 ||
			initial.ChunkSourceBytes != vm.SystemDiskBytes() || incremental.IncrementalDisks != 1 ||
			incremental.ChunkSourceBytes != backup.DiskChunkBytes || incremental.DestinationStoreID != targetStore {
			t.Fatalf("QCOW2 queue didn't continue the verified replica: %+v %+v", initial, incremental)
		}
		repository, _, err := backup.OpenLocalDiskReplica(ctx, targetStore, fileVM, initial.ReplicaID, false)
		must(err)
		defer repository.Close()
		output := filepath.Join(scratch, "restored.qcow2")
		_, err = compute.RestoreLocalQCOW2ReplicaDisk(ctx, repository, fileVM, incremental.OperationID, incremental.ManifestSHA256, "", output)
		must(err)
		run("qemu-img", "compare", "-f", "qcow2", "-F", "qcow2", files[0], output)
		t.Logf("QCOW2 replication read %d bytes in the first job and %d in the next job", initial.ChunkSourceBytes, incremental.ChunkSourceBytes)

		execute(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id)
			VALUES ($1,'storage-admin','organization',$2)`, actor.ID, org)
		observation.Status = "running"
		execute("UPDATE host_resources SET observed_state=$2 WHERE id=$1", resource, observation)
		settings := LocalReplicationPlanInput{Enabled: true, IntervalMinutes: 45, RPOMinutes: 60}
		created, err := service.SaveLocalReplicationPlan(ctx, actor, host, fileVM, targetStore, settings)
		must(err)
		if created.DestinationPoolGUID != "" || created.DestinationStoreID != targetStore ||
			created.LastSnapshotAt == nil || created.LastSnapshotAt.Sub(incremental.CapturedAt).Abs() >= time.Microsecond ||
			created.RPOTargetMet == nil || !*created.RPOTargetMet {
			t.Fatalf("plan did not count the manual point for this datastore: %+v", created)
		}
		if _, err := service.LocalReplicationPlans(ctx, other, host, fileVM); !errors.Is(err, ErrNotFound) {
			t.Fatalf("the plan was visible to another organization: %v", err)
		}
		filePlan := func() LocalReplicationPlan {
			t.Helper()
			plans, err := service.LocalReplicationPlans(ctx, org, host, fileVM)
			must(err)
			if len(plans) != 1 || plans[0].ID != created.ID {
				t.Fatalf("unexpected QCOW2 replication plans: %+v", plans)
			}
			return plans[0]
		}
		due := func() {
			t.Helper()
			execute(`UPDATE local_replication_plans SET available_at=now(),next_run_at=now() WHERE id=$1`, created.ID)
		}
		if !schedule() {
			t.Fatal("scheduler did not evaluate a running QCOW2 guest")
		}
		if waiting := filePlan(); waiting.LastJobID != "" || waiting.LastOutcome != compute.LocalReplicationNeedsStop ||
			!waiting.AvailableAt.After(time.Now()) || !waiting.Enabled {
			t.Fatalf("plan did not defer until VM shutdown: %+v", waiting)
		}
		observation.Status = "stopped"
		execute("UPDATE host_resources SET observed_state=$2 WHERE id=$1", resource, observation)
		due()
		if !schedule() || schedule() {
			t.Fatal("scheduler should enqueue exactly one QCOW2 job after shutdown")
		}
		queued := filePlan()
		if queued.LastStatus != "queued" || queued.LastJobID == "" {
			t.Fatalf("scheduled QCOW2 job was not queued: %+v", queued)
		}
		run("qemu-io", "-f", "qcow2", "-c", "write -P 101 28M 64k", files[0])
		scheduled := point(queued.LastJobID)
		if scheduled.ReplicaID != initial.ReplicaID || scheduled.IncrementalDisks != 1 ||
			scheduled.ChunkSourceBytes != backup.DiskChunkBytes {
			t.Fatalf("scheduled job did not continue from the same replica: %+v", scheduled)
		}
		state := filePlan()
		if state.LastSnapshotAt == nil || state.LastSnapshotAt.Sub(scheduled.CapturedAt).Abs() >= time.Microsecond || state.LastStatus != "completed" {
			t.Fatalf("scheduled point did not update RPO and job status: %+v", state)
		}
		execute(`UPDATE jobs SET result=jsonb_set(result,'{capturedAt}',to_jsonb(now()-interval '2 hours')) WHERE id=$1`, queued.LastJobID)
		if overdue := filePlan(); overdue.ActualRPOSeconds == nil || *overdue.ActualRPOSeconds < 7200 ||
			overdue.RPOTargetMet == nil || *overdue.RPOTargetMet {
			t.Fatalf("overdue QCOW2 point was not detected: %+v", overdue)
		}
		updateInventory(nil)
		due()
		if !schedule() {
			t.Fatal("scheduler did not evaluate a plan with a missing target")
		}
		if waiting := filePlan(); waiting.LastJobID != queued.LastJobID || waiting.LastOutcome != compute.LocalReplicationStore {
			t.Fatalf("scheduler did not defer when the target disappeared: %+v", waiting)
		}
		updateInventory(stores)
		due()
		if !schedule() {
			t.Fatal("QCOW2 plan was not due in the fixture")
		}
		queued = filePlan()
		settings.Revision, settings.Enabled = queued.Revision, false
		paused, err := service.SaveLocalReplicationPlan(ctx, actor, host, fileVM, targetStore, settings)
		must(err)
		claimed, lease, err := service.claim(ctx, ReplicateLocalDisk)
		must(err)
		if claimed.ID != queued.LastJobID {
			t.Fatalf("claimed %s, expected %s", claimed.ID, queued.LastJobID)
		}
		must(service.execute(ctx, claimed, lease))
		result, err := service.Get(ctx, org, claimed.ID)
		must(err)
		if paused.Enabled || result.Status != "failed" || result.ErrorCode != localReplicationPlanChanged {
			t.Fatalf("pausing did not stop the queued QCOW2 job: plan=%+v job=%+v", paused, result)
		}
		settings.Revision, settings.Enabled = paused.Revision, true
		_, err = service.SaveLocalReplicationPlan(ctx, actor, host, fileVM, targetStore, settings)
		must(err)
		execute("DELETE FROM role_assignments WHERE user_id=$1 AND role_id='storage-admin'", actor.ID)
		if !schedule() {
			t.Fatal("scheduler did not evaluate the QCOW2 plan after revocation")
		}
		if revoked := filePlan(); revoked.Enabled || revoked.LastOutcome != localReplicationRevoked {
			t.Fatalf("revoked QCOW2 plan remained active: %+v", revoked)
		}
		t.Log("BBHYPER_QCOW2_PLAN waited while running, dispatched an incremental copy, measured RPO and stopped on pause and revoked permission")

		execute(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id)
			VALUES ($1,'storage-admin','organization',$2)`, actor.ID, org)
		liveRequest := request
		liveRequest.Live = true
		if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), liveRequest); !errors.As(err, &reason) ||
			reason.Code != compute.LocalReplicationNeedsStart {
			t.Fatalf("a stopped QCOW2 guest was accepted for a live capture: %v", err)
		}
		unit := "bbhyper-vm@" + fileVM + ".service"
		run("systemctl", "start", "--no-block", unit)
		t.Cleanup(func() { _ = exec.Command("systemctl", "stop", unit).Run() })
		for {
			state, err := compute.PowerState(ctx, fileVM)
			if err == nil && state == "running" {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
		pid := run("systemctl", "show", "--property=MainPID", "--value", unit)
		observation.Status = "running"
		execute("UPDATE host_resources SET observed_state=$2,observed_at=now() WHERE id=$1", resource, observation)
		setLiveCapability := func(enabled bool) {
			t.Helper()
			execute(`UPDATE host_connections SET capabilities=jsonb_set(capabilities,'{vmLiveQcow2Replication}',to_jsonb($2::boolean))
				WHERE id=$1`, host, enabled)
		}
		setLiveCapability(false)
		if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), liveRequest); !errors.Is(err, ErrPowerUnavailable) {
			t.Fatalf("a host without live capability could queue live replication: %v", err)
		}
		setLiveCapability(true)
		observation.QCOW2LiveEligible = false
		execute("UPDATE host_resources SET observed_state=$2 WHERE id=$1", resource, observation)
		if _, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), liveRequest); !errors.As(err, &reason) ||
			reason.Code != compute.LocalReplicationLiveLayout {
			t.Fatalf("an unsupported running QCOW2 guest could queue live replication: %v", err)
		}
		observation.QCOW2LiveEligible = true
		execute("UPDATE host_resources SET observed_state=$2 WHERE id=$1", resource, observation)
		manual, err := service.SubmitLocalReplication(ctx, actor, host, compute.NewID(), liveRequest)
		must(err)
		livePoint := point(manual.ID)
		if !livePoint.Live || livePoint.ReplicaID != initial.ReplicaID || livePoint.FullDisks != 1 {
			t.Fatalf("manual live job did not publish its capture mode: %+v", livePoint)
		}
		settings.Revision, settings.Enabled, settings.AllowLive = filePlan().Revision, true, true
		livePlan, err := service.SaveLocalReplicationPlan(ctx, actor, host, fileVM, targetStore, settings)
		must(err)
		if !livePlan.AllowLive || !schedule() || schedule() {
			t.Fatalf("the plan did not queue exactly one live job: %+v", livePlan)
		}
		liveScheduled := point(filePlan().LastJobID)
		if !liveScheduled.Live || liveScheduled.ReplicaID != initial.ReplicaID || liveScheduled.IncrementalDisks != 1 {
			t.Fatalf("the live plan did not extend the same replica: %+v", liveScheduled)
		}
		liveOutput := filepath.Join(scratch, "restored-live.qcow2")
		_, err = compute.RestoreLocalQCOW2ReplicaDisk(ctx, repository, fileVM, liveScheduled.OperationID, liveScheduled.ManifestSHA256, "", liveOutput)
		must(err)
		run("qemu-io", "-r", "-f", "qcow2", "-c", "read -P 101 28M 64k", liveOutput)
		if liveRPO := filePlan(); liveRPO.LastSnapshotAt == nil || liveRPO.LastSnapshotAt.Sub(liveScheduled.CapturedAt).Abs() >= time.Microsecond {
			t.Fatalf("the live point did not update the plan's observed RPO: %+v", liveRPO)
		}
		powerState, err := compute.PowerState(ctx, fileVM)
		must(err)
		if powerState != "running" || pid == "0" || run("systemctl", "show", "--property=MainPID", "--value", unit) != pid {
			t.Fatal("live replication changed the running VM's QEMU process")
		}
		t.Log("BBHYPER_QCOW2_LIVE_QUEUE manual and scheduled jobs ran through the installed service and extended a running VM's replica")
	})
}
