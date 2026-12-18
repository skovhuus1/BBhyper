package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestFilesystemSnapshotPlans(t *testing.T) {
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
	schema := pgx.Identifier{"snapshot_" + strings.ReplaceAll(compute.NewID(), "-", "")}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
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

	var adminUser, reader auth.User
	var host string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Snapshot test') RETURNING id::text").Scan(&adminUser.OrganizationID))
	reader.OrganizationID = adminUser.OrganizationID
	for role, user := range map[string]*auth.User{"backup-admin": &adminUser, "read-only": &reader} {
		must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			user.OrganizationID, role+"@example.test").Scan(&user.ID))
		_, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
			VALUES ($1,$2,'organization',$3)`, user.ID, role, user.OrganizationID)
		must(err)
	}
	must(db.QueryRow(ctx, `WITH location AS (INSERT INTO datacenters (organization_id,name)
		VALUES ($1,'Test') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test','https://fixture.invalid','fixture','0.1.0','6.12',
			'{"vmFilesystemSnapshots":true,"vmFilesystemSnapshotRestore":true,"vmPower":true}','reachable',now(),now() FROM location RETURNING id::text`,
		adminUser.OrganizationID).Scan(&host))
	vm, revision := compute.NewID(), strings.Repeat("a", 64)
	observe := func(state string) {
		t.Helper()
		_, err := db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_at,observed_state)
			VALUES ($1,'vm',$2,now(),jsonb_build_object('status',$3::text,'guestAgentEnabled',true,'configurationRevision',$4::text))
			ON CONFLICT (host_id,kind,external_id) DO UPDATE SET observed_state=EXCLUDED.observed_state`, host, vm, state, revision)
		must(err)
	}
	observe("stopped")
	service := &Service{db: db}
	input := FilesystemSnapshotPlanInput{Enabled: true, Cron: "*/5 * * * *", Keep: 3}
	if _, err := service.SaveFilesystemSnapshotPlan(ctx, reader, host, vm, input); !errors.Is(err, ErrFilesystemSnapshotPermission) {
		t.Fatalf("read-only role created a plan: %v", err)
	}
	if _, err := service.FilesystemSnapshotPlans(ctx, compute.NewID(), host); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization could list this host's plans: %v", err)
	}
	plan, err := service.SaveFilesystemSnapshotPlan(ctx, adminUser, host, vm, input)
	must(err)
	if !plan.NextRunAt.After(time.Now()) || !plan.Enabled || plan.Keep != input.Keep {
		t.Fatalf("incorrect initial plan: %+v", plan)
	}
	if _, err := service.SaveFilesystemSnapshotPlan(ctx, adminUser, host, vm, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate plan creation did not conflict: %v", err)
	}
	input.Revision = plan.Revision
	load := func() FilesystemSnapshotPlan {
		t.Helper()
		plans, err := service.FilesystemSnapshotPlans(ctx, adminUser.OrganizationID, host)
		must(err)
		if len(plans) != 1 {
			t.Fatalf("expected one plan: %+v", plans)
		}
		return plans[0]
	}
	due := func() {
		t.Helper()
		_, err := db.Exec(ctx, `UPDATE filesystem_snapshot_plans SET next_run_at=now()-interval '1 minute',available_at=now() WHERE id=$1`, plan.ID)
		must(err)
	}
	process := func(want bool) {
		t.Helper()
		got, err := service.startFilesystemSnapshotPlan(ctx)
		must(err)
		if got != want {
			t.Fatalf("processed %t, want %t", got, want)
		}
	}
	process(false)
	due()
	process(true)
	if waiting := load(); waiting.LastOutcome != "snapshot_vm_waiting" || waiting.LastJobID != "" {
		t.Fatalf("stopped VM did not stay due: %+v", waiting)
	}
	observe("running")
	power, err := service.SubmitPower(ctx, adminUser, host, compute.NewID(),
		PowerRequest{VMID: vm, Action: compute.PowerShutdown}, false)
	must(err)
	due()
	process(true)
	if blocked := load(); blocked.LastOutcome != "vm_power_busy" || blocked.LastJobID != "" {
		t.Fatalf("snapshot overlapped a VM change: %+v", blocked)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", power.ID)
	must(err)
	due()
	type attempt struct {
		processed bool
		err       error
	}
	runs := make(chan attempt, 2)
	for range 2 {
		go func() {
			processed, err := service.startFilesystemSnapshotPlan(ctx)
			runs <- attempt{processed, err}
		}()
	}
	var selected int
	for range 2 {
		result := <-runs
		must(result.err)
		if result.processed {
			selected++
		}
	}
	first := load()
	if selected != 1 || first.LastRunStatus != "queued" || first.LastJobID == "" || !first.NextRunAt.After(time.Now()) {
		t.Fatalf("concurrent schedulers did not queue exactly one snapshot: %+v", first)
	}
	due()
	process(false)

	pending := true
	var calls int
	service.filesystemSnapshot = func(_ context.Context, org, node, id string, request compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
		calls++
		if org != adminUser.OrganizationID || node != host || request.VMID != vm || request.Revision != revision ||
			request.PlanID != plan.ID || request.Keep != input.Keep {
			t.Errorf("incorrect agent snapshot request: %s %s %s %+v", org, node, id, request)
		}
		if pending {
			return compute.FilesystemSnapshotStatus{State: "pending"}, nil
		}
		return compute.FilesystemSnapshotStatus{State: "completed", Receipt: &compute.FilesystemSnapshotReceipt{
			FilesystemSnapshotRequest: request, OperationID: id, Snapshot: "bbh-" + id,
		}}, nil
	}
	execute := func(id string) {
		t.Helper()
		job, lease, err := service.claim(ctx, FilesystemSnapshot)
		must(err)
		if job.ID != id {
			t.Fatalf("worked on %s, expected %s", job.ID, id)
		}
		must(service.execute(ctx, job, lease))
	}
	execute(first.LastJobID)
	_, err = db.Exec(ctx, "UPDATE jobs SET started_at=now()-interval '3 minutes',available_at=now() WHERE id=$1", first.LastJobID)
	must(err)
	execute(first.LastJobID)
	if waiting := load(); waiting.LastRunStatus != "recovery_required" || waiting.LastRunError != filesystemSnapshotUnconfirmed {
		t.Fatalf("unconfirmed operation was lost: %+v", waiting)
	}
	process(false)
	power, err = service.SubmitPower(ctx, adminUser, host, compute.NewID(),
		PowerRequest{VMID: vm, Action: compute.PowerShutdown}, false)
	must(err)
	if err := service.ResumeFilesystemSnapshot(ctx, adminUser, first.LastJobID); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("snapshot retry overlapped a VM change: %v", err)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", power.ID)
	must(err)
	must(service.ResumeFilesystemSnapshot(ctx, adminUser, first.LastJobID))
	execute(first.LastJobID)
	if retrying := load(); retrying.LastRunStatus != "queued" {
		t.Fatalf("snapshot retry did not get a fresh polling window: %+v", retrying)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1", first.LastJobID)
	must(err)
	pending = false
	execute(first.LastJobID)
	if done := load(); done.LastJobID != first.LastJobID || done.LastRunStatus != "completed" || done.LastSnapshotAt == nil || calls != 4 {
		t.Fatalf("resumed operation did not confirm the same job: %+v, %d calls", done, calls)
	}
	observe("stopped")
	restoreInput := FilesystemSnapshotRestoreInput{ID: compute.NewID(), SourceRevision: revision, Name: "Restored VM"}
	_, err = db.Exec(ctx, `UPDATE host_resources SET observed_state=observed_state ||
		'{"dataDisks":[{"slot":1,"sizeGiB":4}]}'::jsonb WHERE host_id=$1 AND kind='vm' AND external_id=$2`, host, vm)
	must(err)
	if _, err := service.SubmitFilesystemSnapshotRestore(ctx, adminUser, host, first.LastJobID, restoreInput); err == nil {
		t.Fatal("snapshot restore queued after a data disk was added")
	}
	observe("stopped")
	failedAuthorization, err := service.SubmitFilesystemSnapshotRestore(ctx, adminUser, host, first.LastJobID, restoreInput)
	must(err)
	restoreCalls := 0
	answerRestore := false
	service.snapshotRestore = func(_ context.Context, org, node string, request compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
		restoreCalls++
		if org != adminUser.OrganizationID || node != host || request.SourceVMID != vm || request.GenerationID != first.LastJobID ||
			request.VMID != restoreInput.ID || request.SourceRevision != revision || request.Name != restoreInput.Name {
			t.Fatalf("incorrect restore dispatch: %+v", request)
		}
		if !answerRestore {
			return compute.FilesystemSnapshotRestoreStatus{}, context.DeadlineExceeded
		}
		return compute.FilesystemSnapshotRestoreStatus{State: "completed", Receipt: &compute.FilesystemSnapshotRestoreReceipt{
			FilesystemSnapshotRestoreRequest: request, VirtualBytes: 1 << 30,
		}}, nil
	}
	workRestore := func(id string) Detail {
		t.Helper()
		job, lease, err := service.claim(ctx, FilesystemSnapshotRestore)
		must(err)
		if job.ID != id {
			t.Fatalf("worked on restore %s, expected %s", job.ID, id)
		}
		must(service.execute(ctx, job, lease))
		detail, err := service.Get(ctx, adminUser.OrganizationID, id)
		must(err)
		return detail
	}
	_, err = db.Exec(ctx, "UPDATE users SET disabled_at=now() WHERE id=$1", adminUser.ID)
	must(err)
	if job := workRestore(failedAuthorization.ID); job.Status != "failed" || job.ErrorCode != filesystemRestorePermission || restoreCalls != 0 {
		t.Fatalf("restore was dispatched after authorization expired: %+v", job)
	}
	_, err = db.Exec(ctx, "UPDATE users SET disabled_at=NULL WHERE id=$1", adminUser.ID)
	must(err)
	restoreInput.ID = compute.NewID()
	restore, err := service.SubmitFilesystemSnapshotRestore(ctx, adminUser, host, first.LastJobID, restoreInput)
	must(err)
	if job := workRestore(restore.ID); job.Status != "retrying" || job.Phase != filesystemRestoreOnHost {
		t.Fatalf("interrupted response lost authorized handoff: %+v", job)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2,available_at=now() WHERE id=$1", restore.ID, maxAttempts-1)
	must(err)
	if job := workRestore(restore.ID); job.Status != "recovery_required" || job.ErrorCode != filesystemRestoreUnconfirmed {
		t.Fatalf("unconfirmed restore was lost: %+v", job)
	}
	if _, err := service.SubmitPower(ctx, adminUser, host, compute.NewID(), PowerRequest{VMID: vm, Action: compute.PowerStart}, false); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("an unconfirmed restore allowed a new source operation: %v", err)
	}
	if err := service.ResumeFilesystemSnapshotRestore(ctx, reader, restore.ID); !errors.Is(err, ErrFilesystemSnapshotPermission) {
		t.Fatalf("read-only role could resume a restore: %v", err)
	}
	must(service.ResumeFilesystemSnapshotRestore(ctx, adminUser, restore.ID))
	answerRestore = true
	if job := workRestore(restore.ID); job.Status != "completed" || restoreCalls != 3 {
		t.Fatalf("restore could not resume the same generation and destination: %+v", job)
	}
	observe("running")

	pausedInput := input
	pausedInput.Enabled = false
	paused, err := service.SaveFilesystemSnapshotPlan(ctx, adminUser, host, vm, pausedInput)
	must(err)
	due()
	process(false)
	_, err = service.SaveFilesystemSnapshotPlan(ctx, adminUser, host, vm, input)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a stale edit overwrote the paused plan: %v", err)
	}
	input.Revision = paused.Revision
	_, err = service.SaveFilesystemSnapshotPlan(ctx, adminUser, host, vm, input)
	must(err)
	due()
	process(true)
	second := load()
	if second.LastJobID == first.LastJobID || second.LastRunStatus != "queued" {
		t.Fatalf("next interval did not get a new operation: %+v", second)
	}
	_, err = db.Exec(ctx, "UPDATE users SET disabled_at=now() WHERE id=$1", adminUser.ID)
	must(err)
	execute(second.LastJobID)
	if blocked := load(); blocked.LastRunError != "snapshot_authorization_revoked" || calls != 4 {
		t.Fatalf("queued operation was sent after permission was revoked: %+v", blocked)
	}
	due()
	process(true)
	if disabled := load(); disabled.Enabled || disabled.LastOutcome != "authorization_revoked" {
		t.Fatalf("disabled owner still had an active snapshot plan: %+v", disabled)
	}
	_, err = db.Exec(ctx, "UPDATE users SET disabled_at=NULL WHERE id=$1", adminUser.ID)
	must(err)
	manualID := compute.NewID()
	if _, err := service.SubmitManualFilesystemSnapshot(ctx, reader, host, vm, manualID); !errors.Is(err, ErrFilesystemSnapshotPermission) {
		t.Fatalf("read-only role could create a manual snapshot: %v", err)
	}
	manual, err := service.SubmitManualFilesystemSnapshot(ctx, adminUser, host, vm, manualID)
	must(err)
	repeat, err := service.SubmitManualFilesystemSnapshot(ctx, adminUser, host, vm, manualID)
	must(err)
	if manual.ID != manualID || repeat.ID != manual.ID || manual.Status != "queued" || load().LastJobID != second.LastJobID {
		t.Fatalf("manual submission changed the schedule or duplicated the job: %+v %+v", manual, repeat)
	}
	expected := compute.FilesystemSnapshotRequest{VMID: vm, PlanID: vm, Revision: revision, Keep: compute.MaxFilesystemSnapshotGenerations}
	service.filesystemSnapshot = func(_ context.Context, org, node, id string, request compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
		if org != adminUser.OrganizationID || node != host || id != manualID || request != expected {
			t.Fatalf("manual job was not dispatched with its own retention group: %+v", request)
		}
		return compute.FilesystemSnapshotStatus{State: "completed", Receipt: &compute.FilesystemSnapshotReceipt{
			FilesystemSnapshotRequest: request, OperationID: id, Snapshot: "bbh-" + id,
		}}, nil
	}
	execute(manualID)
	service.snapshotCatalog = func(_ context.Context, org, node string, query compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error) {
		if org != adminUser.OrganizationID || node != host || query.VMID != vm {
			t.Fatalf("wrong host or VM for snapshot catalog: %+v", query)
		}
		id := first.LastJobID
		if query.PlanID == vm {
			id = manualID
		}
		return compute.FilesystemSnapshotCatalog{FilesystemSnapshotCatalogQuery: query,
			SourceRevision: revision, SourceState: "running", RestoreCapable: true, Generations: []string{id}}, nil
	}
	catalog, err := service.VMFilesystemSnapshots(ctx, adminUser.OrganizationID, host, vm)
	must(err)
	if len(catalog.Generations) != 2 || catalog.Generations[0].ID != manualID ||
		!catalog.Generations[0].Manual || catalog.Generations[0].Location != "local" ||
		catalog.Generations[1].ID != first.LastJobID || catalog.Generations[1].Manual {
		t.Fatalf("manual and scheduled generations were not reported separately: %+v", catalog)
	}
	_, err = db.Exec(ctx, `UPDATE host_resources SET observed_state=observed_state ||
		'{"dataDisks":[{"slot":1}]}'::jsonb WHERE host_id=$1 AND kind='vm' AND external_id=$2`, host, vm)
	must(err)
	catalog, err = service.VMFilesystemSnapshots(ctx, adminUser.OrganizationID, host, vm)
	must(err)
	if len(catalog.Generations) != 2 || !catalog.HasDataDisks || catalog.RestoreCapable || catalog.ReplaceCapable {
		t.Fatalf("old agent allowed a restore with additional disks: %+v", catalog)
	}
}
