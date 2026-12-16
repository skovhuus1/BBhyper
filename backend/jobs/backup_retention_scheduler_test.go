package jobs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestScheduledBackupRetention(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_BACKUP_DB")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, err := pgxpool.New(ctx, dsn)
	must(err)
	defer admin.Close()
	schema := "retention_" + strings.ReplaceAll(compute.NewID(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+identifier)
	must(err)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	must(err)
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	db, err := pgxpool.NewWithConfig(ctx, config)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))

	owner := auth.User{Permissions: []string{RetainBackupsPermission}}
	var host string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Retention fixture') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'retention@example.test','test') RETURNING id::text`, owner.OrganizationID).Scan(&owner.ID))
	_, err = db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
		VALUES ($1,'backup-admin','organization',$2)`, owner.ID, owner.OrganizationID)
	must(err)
	must(db.QueryRow(ctx, `WITH location AS (INSERT INTO datacenters (organization_id,name) VALUES ($1,'Fixture') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test','https://fixture.invalid','fixture','0.1.0','6.12','{"vmBackupRetention":true}','reachable',now(),now()
		FROM location RETURNING id::text`, owner.OrganizationID).Scan(&host))
	service := &Service{db: db}
	var fleet string
	must(db.QueryRow(ctx, `INSERT INTO host_clusters(organization_id,datacenter_id,name)
 SELECT organization_id,datacenter_id,'lab' FROM host_connections WHERE id=$1 RETURNING id::text`, host).Scan(&fleet))
	for i := range 3 {
		var node, agent string
		must(db.QueryRow(ctx, `INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact,cluster_id)
 SELECT organization_id,datacenter_id,gen_random_uuid(),$2,$3,$2,version,kernel,capabilities,'reachable',now(),now(),$4 FROM host_connections WHERE id=$1 RETURNING id::text,agent_id::text`, host, fmt.Sprint("node", i), fmt.Sprintf("https://node%d.invalid", i), fleet).Scan(&node, &agent))
		_, err = db.Exec(ctx, `WITH resource AS (INSERT INTO host_resources(host_id,kind,external_id,observed_at,observed_state)
 VALUES($1,'host',$2,now(),'{"totalMemory":8589934592}') RETURNING id)
 INSERT INTO resource_metric_samples SELECT id,t,t,jsonb_build_object('memoryBytes',1073741824::bigint) FROM resource CROSS JOIN generate_series(now()-interval '95 minutes',now(),interval '5 minutes') t`, node, agent)
		must(err)
		if i == 2 {
			continue
		}
		_, err = db.Exec(ctx, `UPDATE host_connections SET status='unreachable' WHERE id=$1`, node)
		must(err)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		must(err)
		if sent, err := service.forwardEvent(ctx, "127.0.0.1:0"); sent || err == nil {
			t.Fatal("unavailable syslog acknowledged")
		}
		sent, err := service.forwardEvent(ctx, listener.Addr().String())
		must(err)
		if !sent {
			t.Fatal("lost event")
		}
		conn, err := listener.Accept()
		must(err)
		must(conn.SetReadDeadline(time.Now().Add(time.Second)))
		frame := bufio.NewReader(conn)
		var length int
		_, err = fmt.Fscanf(frame, "%d ", &length)
		must(err)
		data := make([]byte, length)
		_, err = io.ReadFull(frame, data)
		must(err)
		conn.Close()
		listener.Close()
		var stamp time.Time
		must(db.QueryRow(ctx, "SELECT occurred_at FROM node_history WHERE host_id=$1 AND forwarded_at IS NOT NULL", node).Scan(&stamp))
		if !strings.Contains(string(data), agent) || !strings.Contains(string(data), stamp.UTC().Format("2006-01-02T15:04:05.000000Z")) {
			t.Fatal(string(data))
		}
	}
	var rating string
	must(db.QueryRow(ctx, `SELECT assessment FROM capacity_projection($1,$2,60,ARRAY[1024]::bigint[],1,1)
 WHERE holdout_mae_mib=0 AND ha_reserve_mib=8192 AND safe_headroom_mib=4096`, owner.OrganizationID, fleet).Scan(&rating))
	if rating != "within_reserve" {
		t.Fatal(rating)
	}
	must(db.QueryRow(ctx, `SELECT assessment FROM capacity_projection($1,$2,60,ARRAY[6144]::bigint[],1,1)`, owner.OrganizationID, fleet).Scan(&rating))
	if rating != "risk" {
		t.Fatal(rating)
	}

	testPowerLoop(t, ctx, service, fleet, owner)
	repository, vm := compute.NewID(), compute.NewID()
	input := BackupRetentionPolicyInput{Enabled: true, Cron: "0 3 * * *", Policy: backup.RetentionPolicy{VMID: vm, KeepLast: 1}, ReclaimBlocks: true}
	policy, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, input)
	must(err)
	if policy.Revision == "" || policy.NextRunAt.UTC().Hour() != 3 || !policy.Enabled {
		t.Fatalf("wrong initial policy: %+v", policy)
	}
	if _, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("an existing policy was overwritten without its revision: %v", err)
	}
	defaultInput := input
	defaultInput.Policy.VMID = ""
	if _, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, defaultInput); !errors.Is(err, ErrBackupRetentionScope) {
		t.Fatalf("an overlapping automatic policy was enabled: %v", err)
	}
	defaultInput.Enabled = false
	pausedDefault, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, defaultInput)
	must(err)
	if pausedDefault.Enabled {
		t.Fatal("an overlapping paused policy was enabled")
	}

	load := func() BackupRetentionPolicy {
		t.Helper()
		policies, err := service.BackupRetentionPolicies(ctx, owner.OrganizationID, host, repository)
		must(err)
		for _, current := range policies {
			if current.ID == policy.ID {
				return current
			}
		}
		t.Fatal("the retention policy disappeared")
		return BackupRetentionPolicy{}
	}
	setDue := func() time.Time {
		t.Helper()
		var due time.Time
		must(db.QueryRow(ctx, `UPDATE backup_retention_policies SET next_run_at=now()-interval '2 hours',available_at=now()
			WHERE id=$1 RETURNING next_run_at`, policy.ID).Scan(&due))
		return due
	}
	planID, digest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	keptPoint, expiredPoint := compute.NewID(), compute.NewID()
	var calls atomic.Int32
	preview := func(_ context.Context, org, node string, query backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error) {
		calls.Add(1)
		if org != owner.OrganizationID || node != host || query.RepositoryID != repository || query.Policy != input.Policy {
			t.Errorf("unexpected scheduled retention preview: %s %s %+v", org, node, query)
		}
		return backup.RetentionPreviewPage{PlanID: planID, AsOf: query.AsOf, PointCount: 2, ExpireCount: 1, Points: []backup.RetentionPoint{
			{ID: keptPoint, VMID: vm, ManifestSHA256: digest, CreatedAt: query.AsOf.Add(-time.Hour), Keep: true},
			{ID: expiredPoint, VMID: vm, ManifestSHA256: digest, CreatedAt: query.AsOf.Add(-2 * time.Hour)},
		}}, nil
	}
	due := setDue()
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	must(err)
	if processed, err := service.processNextBackupRetentionPolicy(ctx, preview); !processed || err != nil {
		t.Fatalf("the scheduler did not detect the unavailable host: %t %v", processed, err)
	}
	if offline := load(); offline.LastOutcome != "host_unavailable" || !offline.NextRunAt.Equal(due) || calls.Load() != 0 {
		t.Fatalf("an offline host changed the retention cadence or received a preview: %+v", offline)
	}
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='reachable' WHERE id=$1", host)
	must(err)
	_, err = db.Exec(ctx, "UPDATE backup_retention_policies SET cron='broken' WHERE id=$1", policy.ID)
	must(err)
	setDue()
	if processed, err := service.processNextBackupRetentionPolicy(ctx, preview); !processed || err != nil {
		t.Fatalf("invalid schedule blocked retention: %t %v", processed, err)
	}
	if invalid := load(); invalid.Enabled || invalid.LastOutcome != "invalid_backup_retention" || calls.Load() != 0 {
		t.Fatalf("malformed schedule reached the host: %+v", invalid)
	}
	_, err = db.Exec(ctx, "UPDATE backup_retention_policies SET cron=$2,enabled=true WHERE id=$1", policy.ID, input.Cron)
	must(err)

	// Put a malformed schedule ahead of a valid plan for an unavailable VM.
	for i, expression := range []string{"broken", "0 3 * * *"} {
		_, err = db.Exec(ctx, `INSERT INTO backup_plans (organization_id,host_id,repository_id,vm_id,actor_id,enabled,cron,next_run_at)
			VALUES ($1,$2,$3,$4,$5,true,$6,now()-make_interval(hours=>$7))`,
			owner.OrganizationID, host, repository, compute.NewID(), owner.ID, expression, 2-i)
		must(err)
	}
	for range 2 {
		if processed, err := service.startBackupPlanRun(ctx); !processed || err != nil {
			t.Fatalf("malformed schedule blocked the backup queue: %t %v", processed, err)
		}
	}
	var pausedInvalid, processedNext int
	must(db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE cron='broken' AND NOT enabled AND last_outcome='invalid_backup_plan'),
		count(*) FILTER(WHERE cron<>'broken' AND last_outcome='vm_not_found') FROM backup_plans WHERE organization_id=$1`,
		owner.OrganizationID).Scan(&pausedInvalid, &processedNext))
	if pausedInvalid != 1 || processedNext != 1 {
		t.Fatal("the next backup plan was not reached")
	}
	setDue()

	var schedulers sync.WaitGroup
	for range 2 {
		schedulers.Go(func() {
			if _, err := service.processNextBackupRetentionPolicy(ctx, preview); err != nil {
				t.Error(err)
			}
		})
	}
	schedulers.Wait()
	first := load()
	if first.LastOutcome != "queued" || first.LastRunStatus != "running" || first.LastExpiryJobID == "" || calls.Load() != 1 {
		t.Fatalf("concurrent schedulers did not queue one retention job: %+v, previews %d", first, calls.Load())
	}
	var payload []byte
	must(db.QueryRow(ctx, "SELECT request FROM jobs WHERE id=$1", first.LastExpiryJobID).Scan(&payload))
	var job backup.RetentionRequest
	must(json.Unmarshal(payload, &job))
	if !job.Valid() || job.Run.PlanID != planID || job.Run.Policy != input.Policy {
		t.Fatalf("the queued job did not preserve the approved preview: %+v", job)
	}

	input.Revision, input.Enabled, input.ReclaimBlocks = first.Revision, false, false
	paused, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, input)
	must(err)
	if paused.Enabled || paused.LastExpiryJobID != first.LastExpiryJobID || paused.Revision == first.Revision {
		t.Fatalf("pausing rewrote the current run: %+v", paused)
	}
	updateJob := func(id, status, code string) {
		t.Helper()
		_, err := db.Exec(ctx, "UPDATE jobs SET status=$2,error_code=$3 WHERE id=$1", id, status, code)
		must(err)
	}
	advance := func() {
		t.Helper()
		if advanced, err := service.advanceBackupRetentionRun(ctx); !advanced || err != nil {
			t.Fatalf("could not advance retention: %t %v", advanced, err)
		}
	}
	updateJob(first.LastExpiryJobID, "recovery_required", "backup_retention_unknown")
	advance()
	if recovery := load(); recovery.LastRunStatus != "recovery_required" || recovery.LastReclaimID != "" {
		t.Fatalf("unconfirmed expiration started collection: %+v", recovery)
	}
	must(service.ResumeBackupRetention(ctx, owner, first.LastExpiryJobID))
	updateJob(first.LastExpiryJobID, "completed", "")
	advance()
	collection := load()
	if collection.LastRunStatus != "running" || collection.LastReclaimID == "" {
		t.Fatalf("the in-flight policy edit removed its original collection step: %+v", collection)
	}
	if advanced, err := service.advanceBackupRetentionRun(ctx); advanced || err != nil {
		t.Fatalf("a pending collection was dispatched twice: %t %v", advanced, err)
	}
	updateJob(collection.LastReclaimID, "completed", "")
	advance()
	if done := load(); done.LastRunStatus != "completed" || done.Enabled {
		t.Fatalf("a completed run reenabled its paused policy: %+v", done)
	}

	input.Revision, input.Enabled = paused.Revision, true
	if _, err := service.SaveBackupRetentionPolicy(ctx, owner, host, repository, input); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `UPDATE backup_retention_policies p SET next_run_at=r.scheduled_at,available_at=now()
		FROM backup_retention_policy_runs r WHERE r.policy_id=p.id AND p.id=$1`, policy.ID)
	must(err)
	if processed, err := service.processNextBackupRetentionPolicy(ctx, preview); !processed || err != nil {
		t.Fatalf("an already executed slot could not be skipped: %t %v", processed, err)
	}
	if duplicate := load(); duplicate.LastOutcome != "already_run" || duplicate.LastExpiryJobID != first.LastExpiryJobID || calls.Load() != 1 {
		t.Fatalf("an already executed slot duplicated the job: %+v", duplicate)
	}
	setDue()
	// Change tag membership between slots. The old member must not be queued again.
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities||'{"vmBackup":true}'::jsonb WHERE id=$1`, host)
	must(err)
	one, two := compute.NewID(), compute.NewID()
	for _, guest := range []string{one, two} {
		_, err = db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_at,observed_state)
 VALUES($1,'vm',$2,now(),jsonb_build_object('status','stopped','configurationRevision',repeat('a',64)))`, host, guest)
		must(err)
	}
	var plan string
	must(db.QueryRow(ctx, `INSERT INTO backup_plans(organization_id,host_id,repository_id,vm_id,actor_id,enabled,cron,next_run_at,selection_tag)
 VALUES($1,$2,$3,$4,$5,true,'0 2 * * *',now(),'night') RETURNING id::text`, owner.OrganizationID, host, repository, one, owner.ID).Scan(&plan))
	var unprotected int
	must(db.QueryRow(ctx, `SELECT count(*) FROM vm_protection WHERE host_id=$1 AND backup_rpo='unprotected' AND replication_rpo='unprotected'`, host).Scan(&unprotected))
	if unprotected != 2 {
		t.Fatal("missing unprotected VMs", unprotected)
	}
	var firstRev string
	for i, guest := range []string{one, two} {
		if i == 1 {
			_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities||'{"vmLiveBackup":true}' WHERE id=$1`, host)
			must(err)
			_, err = db.Exec(ctx, `UPDATE host_resources SET observed_state=observed_state||'{"status":"running"}' WHERE external_id=$1`, two)
			must(err)
			must(service.SetProtection(ctx, owner, host, one, ProtectionSettings{Minutes: 10, Revision: firstRev}))
			_, err = db.Exec(ctx, `UPDATE backup_plans SET next_run_at=now() WHERE id=$1`, plan)
			must(err)
		}
		must(service.SetProtection(ctx, owner, host, guest, ProtectionSettings{Minutes: 10, Tags: []string{"night"}}))
		must(db.QueryRow(ctx, `SELECT revision::text FROM vm_rpo JOIN host_resources v ON resource_id=v.id WHERE external_id=$1`, guest).Scan(&firstRev))
		if ok, err := service.startBackupPlanRun(ctx); !ok || err != nil {
			t.Fatalf("tag slot %v %v", ok, err)
		}
		var job string
		must(db.QueryRow(ctx, `SELECT job_id::text FROM backup_selections WHERE plan_id=$1 AND vm_id=$2 AND outcome='queued'`, plan, guest).Scan(&job))
		var online bool
		must(db.QueryRow(ctx, `SELECT coalesce((request->>'live')::boolean,false) FROM jobs WHERE id=$1`, job).Scan(&online))
		if online != (i == 1) {
			t.Fatal("incorrect live selection")
		}
		var total int
		must(db.QueryRow(ctx, "SELECT count(*) FROM backup_selections WHERE plan_id=$1", plan).Scan(&total))
		if total != i+1 {
			t.Fatal("unexpected member")
		}
		point := compute.NewID()
		_, err = db.Exec(ctx, `UPDATE jobs SET status='completed',finished_at=now(),result=jsonb_build_object('pointId',$2::text) WHERE id=$1`, job, point)
		must(err)
		_, err = db.Exec(ctx, `UPDATE backup_plan_runs SET status='completed' WHERE backup_job_id=$1`, job)
		must(err)
		for _, kind := range []string{"backup.verify", "backup.check"} {
			_, err = db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status,finished_at)
 SELECT gen_random_uuid(),organization_id,actor_id,host_id,$2,request||result,'completed',now() FROM jobs WHERE id=$1`, job, kind)
			must(err)
			var verified, tested bool
			must(db.QueryRow(ctx, `SELECT verified_at IS NOT NULL,tested_at IS NOT NULL FROM vm_protection WHERE vm_id=$1 AND backup_rpo='current'`, guest).Scan(&verified, &tested))
			if !verified || tested != (kind == "backup.check") {
				t.Fatal("restore evidence conflated")
			}
		}
		_, err = db.Exec(ctx, `UPDATE jobs SET created_at=now()-interval '11 minutes' WHERE id=$1`, job)
		must(err)
		var state string
		must(db.QueryRow(ctx, `SELECT backup_rpo FROM vm_protection WHERE vm_id=$1`, guest).Scan(&state))
		_, err = db.Exec(ctx, `INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status,finished_at)
 SELECT gen_random_uuid(),organization_id,actor_id,host_id,'vm.storage.replicate-peer',request,'completed',now() FROM jobs WHERE id=$1`, job)
		must(err)
		var replica string
		must(db.QueryRow(ctx, `SELECT replication_rpo FROM vm_protection WHERE vm_id=$1 AND peer_at IS NOT NULL AND local_at IS NULL`, guest).Scan(&replica))
		if replica != "current" {
			t.Fatal(replica)
		}
		if state != "expired" {
			t.Fatal(state)
		}
	}
	if _, err := service.Protection(ctx, owner.OrganizationID, host); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "DELETE FROM role_assignments WHERE user_id=$1", owner.ID)
	must(err)
	if processed, err := service.processNextBackupRetentionPolicy(ctx, preview); !processed || err != nil {
		t.Fatalf("revoked authorization was not processed: %t %v", processed, err)
	}
	if revoked := load(); revoked.Enabled || revoked.LastOutcome != "authorization_revoked" || calls.Load() != 1 {
		t.Fatalf("revocation ran an unattended operation: %+v", revoked)
	}
}
