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
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/update-engine"
)

func TestUpdateDownloadQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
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
	var actor auth.User
	must(db.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Update job fixture') RETURNING id::text`).Scan(&actor.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash)
		VALUES ($1,'update-queue@example.test','fixture') RETURNING id::text`, actor.OrganizationID).Scan(&actor.ID))
	other := actor
	must(db.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Other update fixture') RETURNING id::text`).Scan(&other.OrganizationID))
	id := compute.NewID()
	request := UpdateDownloadRequest{Channel: "stable", ManifestID: strings.Repeat("a", 64)}
	attempts := 0
	service := &Service{db: db, downloadUpdate: func(_ context.Context, channel, manifestID string) (*update.StagedUpdate, error) {
		if channel != request.Channel || manifestID != request.ManifestID {
			t.Fatal("download changed the pinned release or channel")
		}
		attempts++
		if attempts == 1 {
			return nil, update.ErrReleaseChanged
		}
		return &update.StagedUpdate{ID: manifestID}, nil
	}}
	for range 2 {
		job, err := service.SubmitUpdateDownload(ctx, actor, id, request)
		must(err)
		if job.Status != "queued" || job.HostID != "" || job.ID != id {
			t.Fatalf("unexpected management job: %+v", job)
		}
	}
	if _, err := service.ChangeUpdateDownload(ctx, other, id, "cancel"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-organization cancellation returned %v", err)
	}
	for range 2 {
		job, err := service.ChangeUpdateDownload(ctx, actor, id, "cancel")
		must(err)
		if job.Status != "canceled" || job.FinishedAt == nil {
			t.Fatalf("job was not canceled: %+v", job)
		}
	}
	if history, err := service.UpdateDownloads(ctx, actor.OrganizationID); err != nil || len(history) != 1 {
		t.Fatalf("unexpected update download history: %+v, %v", history, err)
	}
	for _, status := range []string{"failed", "completed"} {
		job, err := service.ChangeUpdateDownload(ctx, actor, id, "retry")
		must(err)
		if job.Status != "queued" || job.Attempts != 0 || job.FinishedAt != nil {
			t.Fatalf("retry did not reset the same update job: %+v", job)
		}
		job, lease, err := service.claim(ctx, DownloadUpdate)
		must(err)
		if _, err := service.ChangeUpdateDownload(ctx, actor, id, "cancel"); !errors.Is(err, ErrConflict) {
			t.Fatalf("cancelling a running download returned %v", err)
		}
		must(service.execute(ctx, job, lease))
		detail, err := service.Get(ctx, actor.OrganizationID, id)
		must(err)
		if detail.Status != status || detail.Attempts != 1 {
			t.Fatalf("unexpected persisted result: %+v", detail)
		}
	}
	var activeAlerts, resolvedAlerts int
	must(db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE resolved_at IS NULL),
		count(*) FILTER (WHERE resolved_at IS NOT NULL) FROM alerts
		WHERE organization_id=$1 AND subject_id=$2 AND kind='job.failed' AND host_id IS NULL`,
		actor.OrganizationID, id).Scan(&activeAlerts, &resolvedAlerts))
	if activeAlerts != 0 || resolvedAlerts != 1 {
		t.Fatalf("unexpected alert lifecycle: %d active, %d resolved", activeAlerts, resolvedAlerts)
	}
}

func TestUpdateDeliveryQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	timeout := 25 * time.Second
	if os.Getenv("BBHYPER_VIRTUAL_ROLLOUT") != "" {
		timeout = 150 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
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
	var actor, outside auth.User
	must(db.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Update distribution fixture') RETURNING id::text`).Scan(&actor.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Outside update distribution fixture') RETURNING id::text`).Scan(&outside.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'update-distribution@example.test','fixture')
		RETURNING id::text`, actor.OrganizationID).Scan(&actor.ID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'outside-update-distribution@example.test','fixture')
		RETURNING id::text`, outside.OrganizationID).Scan(&outside.ID))
	mustExec := func(sql string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, sql, args...)
		must(err)
	}
	var host string
	mustExec(`INSERT INTO datacenters (organization_id,name) VALUES ($1,'Distribution fixture')`, actor.OrganizationID)
	must(db.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test node','https://fixture.invalid','fixture','0.1.0','6.12','{}','reachable',now(),now()
		FROM datacenters WHERE organization_id=$1 RETURNING id::text`, actor.OrganizationID).Scan(&host))
	request := UpdateDownloadRequest{Channel: "stable", ManifestID: strings.Repeat("a", 64)}
	attempts := 0
	service := &Service{db: db, deliverUpdate: func(_ context.Context, org, destination, channel, manifest string) (update.StagedUpdate, error) {
		if org != actor.OrganizationID || destination != host || manifest != request.ManifestID || channel != request.Channel {
			t.Fatal("delivery changed the pinned release or destination")
		}
		attempts++
		if attempts == 1 {
			return update.StagedUpdate{}, context.DeadlineExceeded
		}
		return update.StagedUpdate{ID: manifest, Reused: true, Manifest: update.Manifest{Channel: channel, Version: "0.2.0"}}, nil
	}}
	id := compute.NewID()
	if _, err := service.SubmitUpdateDelivery(ctx, outside, host, id, request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outside organization received access to the destination: %v", err)
	}
	for range 2 {
		queued, err := service.SubmitUpdateDelivery(ctx, actor, host, id, request)
		must(err)
		if queued.Kind != DeliverUpdate || queued.HostID != host || queued.ID != id {
			t.Fatalf("unexpected delivery job: %+v", queued)
		}
	}
	if _, err := service.ChangeUpdateDelivery(ctx, outside, id, "cancel"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outside organization canceled the delivery: %v", err)
	}
	if _, err := service.ChangeUpdateDownload(ctx, actor, id, "cancel"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("download action accepted a delivery identifier: %v", err)
	}
	_, err = service.ChangeUpdateDelivery(ctx, actor, id, "cancel")
	must(err)
	_, err = service.ChangeUpdateDelivery(ctx, actor, id, "retry")
	must(err)
	for _, status := range []string{"retrying", "completed"} {
		job, lease, err := service.claim(ctx, DeliverUpdate)
		must(err)
		must(service.execute(ctx, job, lease))
		detail, err := service.Get(ctx, actor.OrganizationID, id)
		must(err)
		if detail.Status != status || detail.Attempts != attempts {
			t.Fatalf("unexpected persisted delivery: %+v", detail)
		}
		mustExec(`UPDATE jobs SET available_at=now() WHERE id=$1`, id)
	}
	owned, err := service.UpdateDeliveries(ctx, actor.OrganizationID)
	must(err)
	foreign, err := service.UpdateDeliveries(ctx, outside.OrganizationID)
	must(err)
	if len(owned) != 1 || owned[0].ID != id || len(foreign) != 0 {
		t.Fatalf("unexpected scoped delivery history: %d / %d", len(owned), len(foreign))
	}
	planID := strings.Repeat("b", 64)
	service.planUpdate = func(_ context.Context, org, destination, manifest string, input agent.UpdatePlanRequest) (update.NodePreview, error) {
		if org != actor.OrganizationID || destination != host || manifest != request.ManifestID || input.Channel != request.Channel ||
			(input.ExpectedPlan != "" && input.ExpectedPlan != planID) {
			t.Fatal("node plan changed the previous job's pinned inputs")
		}
		return update.NodePreview{ManifestID: manifest, PlanID: planID, Channel: input.Channel, InstalledVersion: "0.1.0", Version: "0.2.0",
			Add: 2, ReviewConfig: []string{"etc/bbhyper/nginx.conf"}, Prepared: input.ExpectedPlan != ""}, nil
	}
	previewID := compute.NewID()
	prepareID := compute.NewID()
	if _, err := service.SubmitUpdatePlan(ctx, outside, id, previewID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outside organization could preview a delivered release: %v", err)
	}
	if _, err := service.SubmitUpdatePlan(ctx, actor, id, prepareID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delivery alone could authorize preparation: %v", err)
	}
	for range 2 {
		preview, err := service.SubmitUpdatePlan(ctx, actor, id, previewID, false)
		must(err)
		if preview.ID != previewID || preview.HostID != host || preview.Kind != PlanUpdate || preview.Status != "queued" {
			t.Fatalf("unexpected preview job: %+v", preview)
		}
	}
	if _, err := service.SubmitUpdatePlan(ctx, actor, previewID, prepareID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending preview could authorize preparation: %v", err)
	}
	preview, lease, err := service.claim(ctx, PlanUpdate)
	must(err)
	must(service.execute(ctx, preview, lease))
	if _, err := service.SubmitUpdatePlan(ctx, outside, previewID, prepareID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outside organization could approve a completed plan: %v", err)
	}
	prepare, err := service.SubmitUpdatePlan(ctx, actor, previewID, prepareID, true)
	must(err)
	if prepare.ID != prepareID || prepare.HostID != host || prepare.Kind != PrepareUpdate {
		t.Fatalf("unexpected preparation job: %+v", prepare)
	}
	prepare, lease, err = service.claim(ctx, PrepareUpdate)
	must(err)
	must(service.execute(ctx, prepare, lease))
	var accepted string
	must(db.QueryRow(ctx, `SELECT result->>'planId' FROM jobs WHERE id=$1 AND status='completed'`, prepareID).Scan(&accepted))
	if accepted != planID {
		t.Fatalf("the prepared plan changed: %s", accepted)
	}
	plans, err := service.UpdatePlans(ctx, actor.OrganizationID)
	must(err)
	all, err := service.List(ctx, actor.OrganizationID)
	must(err)
	if len(plans) != 2 || len(all) != 3 {
		t.Fatalf("unexpected node plan history %d / %d", len(plans), len(all))
	}
	service.planUpdate = func(_ context.Context, _, _, _ string, input agent.UpdatePlanRequest) (update.NodePreview, error) {
		if input.ExpectedPlan != planID {
			t.Fatal("preparation did not use the approved plan")
		}
		return update.NodePreview{}, agent.VMError{Code: "update_plan_changed"}
	}
	staleID := compute.NewID()
	_, err = service.SubmitUpdatePlan(ctx, actor, previewID, staleID, true)
	must(err)
	stale, lease, err := service.claim(ctx, PrepareUpdate)
	must(err)
	must(service.execute(ctx, stale, lease))
	detail, err := service.Get(ctx, actor.OrganizationID, staleID)
	must(err)
	if detail.Status != "failed" || detail.ErrorCode != "update_plan_changed" || len(detail.Result) != 0 {
		t.Fatalf("expected the stale approval error without a receipt: %+v", detail)
	}
	current := update.ObserveBootNode(nil)
	mustExec(`UPDATE host_connections SET capabilities='{"bootUpdates":true}',boot_update=$2,boot_update_seen_at=now() WHERE id=$1`, host, current)
	scheduleID := compute.NewID()
	if _, err := service.SubmitScheduleBootUpdate(ctx, outside, prepareID, scheduleID, current.Revision, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign organization scheduled a preparation: %v", err)
	}
	if _, err := service.SubmitScheduleBootUpdate(ctx, actor, prepareID, scheduleID, current.Revision, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unapproved configuration was scheduled: %v", err)
	}
	if _, err := service.SubmitScheduleBootUpdate(ctx, actor, prepareID, scheduleID, strings.Repeat("c", 64), true); !errors.Is(err, ErrConflict) {
		t.Fatalf("the host observation was not enforced: %v", err)
	}
	if _, err := service.SubmitScheduleBootUpdate(ctx, actor, prepareID, scheduleID, current.Revision, true); err != nil {
		t.Fatal(err)
	}
	service.controlBootUpdate = func(_ context.Context, org, destination string, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
		if org != actor.OrganizationID || destination != host || input.PlanID != planID || input.Revision != current.Revision {
			t.Fatalf("boot control changed its approved destination or plan: %+v", input)
		}
		receipt := update.BootNodeUpdate{PlanID: planID, Channel: "stable", State: "scheduled", Version: "0.2.0",
			ScheduledBoot: compute.NewID(), OperationID: input.OperationID, ReplaceConfig: true}
		if input.Action == "cancel" {
			receipt.State = "canceled"
		}
		current = update.ObserveBootNode(&receipt)
		return receipt, nil
	}
	boot, lease, err := service.claim(ctx, BootUpdate)
	must(err)
	must(service.execute(ctx, boot, lease))
	mustExec(`UPDATE host_connections SET boot_update=$2 WHERE id=$1`, host, current)
	if _, err := service.SubmitScheduleBootUpdate(ctx, actor, prepareID, scheduleID, update.ObserveBootNode(nil).Revision, true); err != nil {
		t.Fatalf("replay of the completed job did not return its original result: %v", err)
	}
	rebootID := compute.NewID()
	if _, err := service.SubmitRebootForUpdate(ctx, actor, host, rebootID, planID, current.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("an old agent was allowed to receive a restart request: %v", err)
	}
	mustExec(`UPDATE host_connections SET capabilities='{"bootUpdates":true,"bootReboot":true}' WHERE id=$1`, host)
	if _, err := service.SubmitRebootForUpdate(ctx, outside, host, rebootID, planID, current.Revision); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization requested a restart: %v", err)
	}
	mustExec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,'container','web','{"status":"running"}',now())`, host)
	rejectGuest := func() {
		t.Helper()
		if _, err := service.SubmitRebootForUpdate(ctx, actor, host, rebootID, planID, current.Revision); !errors.Is(err, ErrConflict) {
			t.Fatalf("standalone reboot with active or stale guest: %v", err)
		}
	}
	rejectGuest()
	mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}',observed_at=now()-interval '10 minutes' WHERE host_id=$1 AND external_id='web'`, host)
	rejectGuest()
	mustExec(`UPDATE host_resources SET observed_at=now() WHERE host_id=$1 AND external_id='web'`, host)
	if _, err := service.SubmitRebootForUpdate(ctx, actor, host, rebootID, planID, current.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitRebootForUpdate(ctx, actor, host, compute.NewID(), planID, current.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate reboot accepted: %v", err)
	}
	if _, err := service.SubmitRebootForUpdate(ctx, actor, host, rebootID, planID, current.Revision); err != nil {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	mustExec(`DELETE FROM host_resources WHERE host_id=$1 AND kind='container' AND external_id='web'`, host)
	control := service.controlBootUpdate
	service.controlBootUpdate = func(_ context.Context, org, destination string, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
		if org != actor.OrganizationID || destination != host || input.Action != "reboot" || input.PlanID != planID || input.OperationID != rebootID {
			t.Fatalf("restart was not bound to its approved host and plan: %+v", input)
		}
		return update.BootNodeUpdate{}, agent.VMError{Code: "update_boot_workloads_active"}
	}
	boot, lease, err = service.claim(ctx, BootUpdate)
	must(err)
	must(service.execute(ctx, boot, lease))
	detail, err = service.Get(ctx, actor.OrganizationID, rebootID)
	must(err)
	if detail.Status != "failed" || detail.ErrorCode != "update_boot_workloads_active" || len(detail.Result) != 0 {
		t.Fatalf("active workload rejection was not recorded: %+v", detail)
	}
	if _, err := service.ChangeBootUpdateJob(ctx, actor, rebootID, "retry"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a restart blocked by active workloads could retry without fresh approval: %v", err)
	}
	mustExec(`UPDATE jobs SET error_code='update_boot_interrupted' WHERE id=$1`, rebootID)
	if _, err := service.ChangeBootUpdateJob(ctx, actor, rebootID, "retry"); !errors.Is(err, ErrConflict) {
		t.Fatalf("interrupted reboot reused old approval: %v", err)
	}
	service.controlBootUpdate = control
	cancelID := compute.NewID()
	if _, err := service.SubmitCancelBootUpdate(ctx, outside, host, cancelID, planID, current.Revision); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign organization canceled a reservation: %v", err)
	}
	if _, err := service.SubmitCancelBootUpdate(ctx, actor, host, cancelID, planID, current.Revision); err != nil {
		t.Fatal(err)
	}
	boot, lease, err = service.claim(ctx, BootUpdate)
	must(err)
	must(service.execute(ctx, boot, lease))
	detail, err = service.Get(ctx, actor.OrganizationID, cancelID)
	must(err)
	if detail.Status != "completed" || current.Update == nil || current.Update.State != "canceled" {
		t.Fatalf("cancellation did not produce its result: %+v", detail)
	}
	mustExec(`UPDATE host_connections SET boot_update=$2,boot_update_seen_at=now() WHERE id=$1`, host, current)
	rescheduleID := compute.NewID()
	_, err = service.SubmitScheduleBootUpdate(ctx, actor, prepareID, rescheduleID, current.Revision, true)
	must(err)
	service.controlBootUpdate = func(ctx context.Context, org, destination string, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
		_, err := control(ctx, org, destination, input)
		must(err)
		mustExec(`UPDATE host_connections SET boot_update=$2 WHERE id=$1`, host, current)
		return update.BootNodeUpdate{}, context.DeadlineExceeded
	}
	boot, lease, err = service.claim(ctx, BootUpdate)
	must(err)
	must(service.execute(ctx, boot, lease))
	detail, err = service.Get(ctx, actor.OrganizationID, rescheduleID)
	must(err)
	if detail.Status != "completed" || current.Update == nil || current.Update.State != "scheduled" {
		t.Fatalf("an interrupted reply lost a confirmed host result: %+v", detail)
	}
	// Two administrators cannot concurrently reboot two different members.
	cluster, peer := compute.NewID(), compute.NewID()
	mustExec(`INSERT INTO host_clusters(id,organization_id,datacenter_id,name)
 SELECT $1,organization_id,datacenter_id,'Cluster update' FROM host_connections WHERE id=$2`, cluster, host)
	mustExec(`UPDATE host_connections SET cluster_id=$2,boot_update_seen_at=now(),last_contact=now() WHERE id=$1`, host, cluster)
	mustExec(`INSERT INTO host_connections(id,organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact,boot_update_seen_at,boot_update)
 SELECT $1,organization_id,datacenter_id,cluster_id,gen_random_uuid(),'Peer','https://peer.invalid','peer',version,kernel,capabilities,status,now(),now(),now(),boot_update FROM host_connections WHERE id=$2`, peer, host)
	submit := func(node string) (Job, error) {
		return service.SubmitRebootForUpdate(ctx, actor, node, compute.NewID(), planID, current.Revision)
	}
	reject := func(node string) {
		t.Helper()
		if _, err := submit(node); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected cluster admission conflict: %v", err)
		}
	}
	blocker := func(target, want string) {
		t.Helper()
		var got string
		must(db.QueryRow(ctx, `SELECT COALESCE(cluster_reboot_blocker($1,$2,$3,NULL),'')`, cluster, actor.OrganizationID, target).Scan(&got))
		if got != want {
			t.Fatalf("restart blocker %q, want %q", got, want)
		}
	}
	mustExec(`UPDATE host_connections SET status='unreachable' WHERE id=$1`, peer)
	blocker(host, "observation")
	reject(host)
	mustExec(`UPDATE host_connections SET status='reachable' WHERE id=$1`, peer)
	mustExec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,'vm','busy','{"status":"running"}',now())`, host)
	blocker(host, "guests")
	reject(host)
	mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}' WHERE host_id=$1 AND external_id='busy'`, host)
	blocker(host, "")
	restartID := compute.NewID()
	mustExec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request) VALUES($1,$2,$3,$4,'host.restart',$5)`, restartID, actor.OrganizationID, actor.ID, peer, update.HostRestartCommand{OperationID: restartID, BootID: compute.NewID()})
	blocker(host, "reservation")
	reject(host)
	// Lose a peer after the manual restart has already been queued.
	manual, token, err := service.claim(ctx, RestartHost)
	must(err)
	if manual.ID != restartID {
		t.Fatal("wrong manual restart claimed")
	}
	service.controlHostRestart = func(context.Context, string, string, update.HostRestartCommand) (update.HostRestartReceipt, error) {
		t.Fatal("blocked manual restart reached agent")
		return update.HostRestartReceipt{}, nil
	}
	expectWait := func(lease string) {
		t.Helper()
		_, err := service.runHostRestart(ctx, manual, lease)
		var waiting hostJobPending
		if !errors.As(err, &waiting) || waiting.phase != hostRestartWaiting {
			t.Fatalf("expected deferred restart, got %v", err)
		}
	}
	mustExec(`UPDATE host_connections SET status='unreachable' WHERE id=$1`, host)
	expectWait(token)
	mustExec(`UPDATE host_connections SET status='reachable' WHERE id=$1`, host)
	expectWait(compute.NewID())
	mustExec(`UPDATE jobs SET status='completed',lease_token=NULL,lease_until=NULL,finished_at=now() WHERE id=$1`, restartID)
	blocker(host, "")
	type attempt struct {
		job Job
		err error
	}
	results := make(chan attempt, 2)
	for _, node := range []string{host, peer} {
		go func() { j, e := submit(node); results <- attempt{j, e} }()
	}
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	must(a.err)
	if !errors.Is(b.err, ErrConflict) {
		t.Fatalf("concurrent reboot not blocked: %v", b.err)
	}
	next := peer
	if a.job.HostID == peer {
		next = host
	}
	receipt := *current.Update
	receipt.State = "rebooting"
	receipt.OperationID = a.job.ID
	mustExec(`UPDATE jobs SET status='completed',finished_at=now(),result=$2 WHERE id=$1`, a.job.ID, receipt)
	reject(next)
	observe := func(observation update.BootNodeObservation) {
		t.Helper()
		tx, err := db.Begin(ctx)
		must(err)
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, `UPDATE host_connections SET boot_update=$2,boot_update_seen_at=now() WHERE id=$1`, a.job.HostID, observation)
		must(err)
		must(ReconcileObservedBootUpdate(ctx, tx, a.job.HostID, observation))
		must(tx.Commit(ctx))
	}
	observe(update.ObserveBootNode(nil))
	blocker(next, "reservation")
	reject(next)
	unrelated := receipt
	unrelated.State = "installed"
	unrelated.OperationID = compute.NewID()
	observe(update.ObserveBootNode(&unrelated))
	reject(next)
	unrelated.OperationID = receipt.OperationID
	unrelated.ScheduledBoot = compute.NewID()
	observe(update.ObserveBootNode(&unrelated))
	reject(next)
	for _, state := range []string{"rebooting", "recovery_required", "installed"} {
		receipt.State = state
		observe(update.ObserveBootNode(&receipt))
		if state != "installed" {
			reject(next)
		}
	}
	blocker(next, "")
	nextJob, err := submit(next)
	must(err)
	_, err = service.ChangeBootUpdateJob(ctx, actor, nextJob.ID, "cancel")
	must(err)
	blocker(next, "")
	receipt.State = "failed"
	observe(update.ObserveBootNode(&receipt))
	blocker(next, "health")
	reject(next)
	mustExec(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,'super-admin','organization',$2)`, actor.ID, actor.OrganizationID)
	mustExec(`UPDATE host_connections SET boot_update=$2,boot_update_seen_at=now(),last_contact=now() WHERE cluster_id=$1`, cluster, current)
	plan := RolloutApproval{ID: compute.NewID(), Action: "start", Approved: true}
	for _, node := range []string{host, peer} {
		plan.Hosts = append(plan.Hosts, RolloutTarget{Host: node, Revision: current.Revision})
	}
	must(service.ChangeRollout(ctx, actor, cluster, plan))
	if err := service.ChangeRollout(ctx, actor, cluster, plan); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate rollout", err)
	}
	advance := func(state, reason string, index int) Rollout {
		t.Helper()
		resumed := &Service{db: db, controlRolloutMove: service.controlRolloutMove}
		must(resumed.advanceRollout(ctx))
		list, err := resumed.Rollouts(ctx, actor.OrganizationID)
		must(err)
		if len(list) != 1 || list[0].State != state || list[0].Reason != reason || list[0].Index != index {
			t.Fatalf("expected %s %s %d got %+v", state, reason, index, list)
		}
		return list[0]
	}
	mustExec(`UPDATE host_resources SET observed_state='{"status":"running"}' WHERE host_id=$1 AND external_id='busy'`, host)
	advance("paused", "guests", 0)
	mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}' WHERE host_id=$1 AND external_id='busy'`, host)
	plan.Action = "resume"
	must(service.ChangeRollout(ctx, actor, cluster, plan))
	rollout := advance("running", "rebooting", 0)
	advance("running", "rebooting", 0)
	step := rollout.Steps[0]
	receipt = *current.Update
	receipt.State = "rebooting"
	receipt.OperationID = step.Operation
	mustExec(`UPDATE jobs SET status='completed',finished_at=now(),result=$2 WHERE id=$1`, step.Operation, receipt)
	advance("running", "rebooting", 0)
	receipt.State = "installed"
	mustExec(`UPDATE host_connections SET boot_update=$2 WHERE id=$1`, host, update.ObserveBootNode(&receipt))
	advance("running", "rebooting", 0)
	mustExec(`UPDATE jobs SET cluster_reboot_pending=false WHERE id=$1`, step.Operation)
	advance("running", "rebooting", 0)
	mustExec(`UPDATE host_connections SET version=$2 WHERE id=$1`, host, receipt.Version)
	advance("running", "", 1)
	advance("running", "rebooting", 1)
	mustExec(`UPDATE jobs SET status='failed',finished_at=now(),error_code='update_boot_changed' WHERE id=$1`, rollout.Steps[1].Operation)
	advance("failed", "job", 1)
	// A fresh approval for an entirely rescheduled cluster must also finish.
	plan.Action, plan.ID = "start", compute.NewID()
	plan.Evacuate = true
	plan.Automatic = true
	live := true
	vm := compute.NewID()
	mustExec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,'vm',$3,'{"status":"running"}',now()),($2,'vm',$3,'{"status":"stopped"}',now())`, host, peer, vm)
	var lastMove compute.RolloutMove
	lost := true
	lab := startRolloutLab(t, ctx)
	position := 0
	service.controlRolloutMove = func(_ context.Context, org, node string, c compute.RolloutMove) (compute.RolloutMove, error) {
		if org != actor.OrganizationID || !c.Valid() || c.VM.ID != vm || c.VM.ClusterID != cluster {
			t.Fatal("unexpected move", c)
		}
		if c.Phase == "prepare" {
			c.Profile = strings.Repeat("3", 64)
			c.Phase = "release"
			c.Move.ID = c.Operation
			c.Move.Previous.VM = c.VM
			c.Move.Previous.Owner.NodeID = c.Source
			c.Move.Previous.Owner.BootID = compute.NewID()
			c.Move.Previous.Generation = 1
			c.Move.Destination.NodeID = c.Target
			c.Move.Destination.BootID = compute.NewID()
			if lab != nil {
				c.Move.Previous.Owner.BootID = lab.nodes[position].bootID
				c.Move.Destination.BootID = lab.nodes[1-position].bootID
				c.Profile = lab.nodes[1-position].profile
			}
			c.Revision = strings.Repeat("a", 64)
			c.Challenge = strings.Repeat("b", 64)
			lastMove = c
			return c, nil
		} else if c.Move != lastMove.Move {
			t.Fatal("changed operation after retry")
		}
		if c.Phase == "inspect" {
			c.Live = live
			if lab != nil {
				c.Live = c.Profile == lab.nodes[position].profile
				if c.Live != live {
					t.Fatal("unexpected host CPU profile match")
				}
			}
		} else if c.Live != live {
			t.Fatal("wrong transfer mode")
		}
		if c.Phase == "release" {
			lab.move(position, c.Live)
		}
		if c.Phase == "release" && lost {
			lost = false
			return compute.RolloutMove{}, context.DeadlineExceeded
		}
		return c, nil
	}
	mustExec(`UPDATE host_connections SET boot_update=$2,boot_update_seen_at=now(),last_contact=now(),version='0.1.0' WHERE cluster_id=$1`, cluster, current)
	check := MoveCheck{Source: host, Target: peer, VM: vm}
	probe := service.controlRolloutMove
	var phases []string
	rejectInspection := false
	service.controlRolloutMove = func(ctx context.Context, org, node string, c compute.RolloutMove) (compute.RolloutMove, error) {
		phases = append(phases, c.Phase)
		if c.Phase == "prepare" && node != peer || c.Phase == "inspect" && node != host || c.Phase != "prepare" && c.Phase != "inspect" {
			t.Fatal("preflight attempted a move or used the wrong host", c.Phase, node)
		}
		if rejectInspection && c.Phase == "inspect" {
			return compute.RolloutMove{}, context.DeadlineExceeded
		}
		return probe(ctx, org, node, c)
	}
	rejectCheck := func(a auth.User, in MoveCheck) {
		t.Helper()
		if _, err := service.CheckRolloutMove(ctx, a, cluster, in); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected preflight conflict, got %v", err)
		}
	}
	otherActor := actor
	otherActor.OrganizationID = compute.NewID()
	rejectCheck(otherActor, check)
	otherActor = actor
	otherActor.ID = compute.NewID()
	rejectCheck(otherActor, check)
	rejectCheck(actor, MoveCheck{Source: host, Target: compute.NewID(), VM: vm})
	rejectCheck(actor, MoveCheck{Source: host, Target: peer, VM: compute.NewID()})
	for _, bad := range []string{"present=false", "observation_valid=false", "observed_at=now()-interval '3 minutes'", "observed_state='{\"status\":\"running\"}'"} {
		mustExec(`UPDATE host_resources SET `+bad+` WHERE host_id=$1 AND external_id=$2`, peer, vm)
		rejectCheck(actor, check)
		mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}',observed_at=now(),observation_valid=true,present=true WHERE host_id=$1 AND external_id=$2`, peer, vm)
	}
	if len(phases) > 0 {
		t.Fatal("probed an unverified VM", phases)
	}
	rejectInspection = true
	rejectCheck(actor, check)
	rejectInspection = false
	phases = nil
	gotLive, err := service.CheckRolloutMove(ctx, actor, cluster, check)
	must(err)
	if !gotLive || strings.Join(phases, ",") != "prepare,inspect" {
		t.Fatal("incomplete live preflight", phases, gotLive)
	}
	if lab == nil {
		live = false
		gotLive, err = service.CheckRolloutMove(ctx, actor, cluster, check)
		must(err)
		if gotLive {
			t.Fatal("expected cold fallback")
		}
		live = true
	}
	checkedOp := lastMove.Operation
	must(service.ChangeRollout(ctx, actor, cluster, plan))
	phases = nil
	rejectCheck(actor, check)
	if len(phases) > 0 {
		t.Fatal("probe interfered with active rollout")
	}
	service.controlRolloutMove = probe
	for i := range plan.Hosts {
		position = i
		if i == 0 {
			advance("running", "migrating", i)
			if lastMove.Operation == checkedOp {
				t.Fatal("reused preflight instead of checking again")
			}
		} else {
			live = false
			advance("running", "releasing", i)
		}
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, _, err := enqueue(ctx, tx, actor, plan.Hosts[i].Host, compute.NewID(), PowerVM, PowerRequest{VMID: vm, Action: compute.PowerStart})
			return err
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatal("power admitted during evacuation", err)
		}
		if i == 0 {
			advance("paused", "move_failed", i)
			reject(peer)
			plan.Action = "cancel"
			if !errors.Is(service.ChangeRollout(ctx, actor, cluster, plan), ErrConflict) {
				t.Fatal("abandoned an unconfirmed release")
			}
			plan.Action = "resume"
			must(service.ChangeRollout(ctx, actor, cluster, plan))
		}
		advance("running", "activating", i)
		advance("running", "verifying", i)
		advance("running", "verifying", i)
		mustExec(`UPDATE host_resources SET observed_state=CASE WHEN host_id=$1 THEN '{"status":"stopped"}'::jsonb ELSE '{"status":"running"}'::jsonb END,observed_at=clock_timestamp() WHERE external_id=$2`, plan.Hosts[i].Host, vm)
		confirmed := advance("running", "moved", i)
		if len(confirmed.Moves) != i+1 || (!live && confirmed.Moves[0].Reason != "profile") || confirmed.Moves[0].VM != vm || confirmed.Moves[0].Live != live || confirmed.Moves[0].Phase != "confirmed" {
			t.Fatalf("migration history %+v", confirmed.Moves)
		}
		if i == 0 {
			if lab != nil {
				lab.nodes[1].action("pause")
				mustExec(`UPDATE host_resources SET observed_state='{"status":"paused"}' WHERE host_id=$1 AND external_id=$2`, peer, vm)
			} else {
				mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}' WHERE host_id=$1 AND external_id=$2`, peer, vm)
			}
			advance("paused", "guest_health", i)
			if lab != nil {
				lab.nodes[1].action("unpause")
			}
			mustExec(`UPDATE host_resources SET observed_state='{"status":"running"}' WHERE host_id=$1 AND external_id=$2`, peer, vm)
			must(service.ChangeRollout(ctx, actor, cluster, plan))
		}
		r := advance("running", "rebooting", i)
		step := r.Steps[i]
		lab.reboot(i, step.Version)
		receipt := *current.Update
		receipt.OperationID = step.Operation
		receipt.State = "rebooting"
		mustExec(`UPDATE jobs SET status='completed',finished_at=now(),result=$2 WHERE id=$1`, step.Operation, receipt)
		receipt.State = "installed"
		observed := update.ObserveBootNode(&receipt)
		tx, err := db.Begin(ctx)
		must(err)
		_, err = tx.Exec(ctx, `UPDATE host_connections SET boot_update=$2,boot_update_seen_at=now(),last_contact=now(),version=$3 WHERE id=$1`, step.Host, observed, receipt.Version)
		must(err)
		must(ReconcileObservedBootUpdate(ctx, tx, step.Host, observed))
		must(tx.Commit(ctx))
		state := "running"
		if i == len(plan.Hosts)-1 {
			state = "completed"
		}
		advance(state, "", i+1)
	}
	advance("completed", "", len(plan.Hosts))
	// No update is scheduled. Move exactly the chosen guest, then drain
	// the peer and keep its reservation until explicit maintenance exit.
	if lab != nil {
		return
	}
	otherCluster := compute.NewID()
	mustExec(`INSERT INTO host_clusters(id,organization_id,datacenter_id,name)
 SELECT $1,organization_id,datacenter_id,'Federated target' FROM host_connections WHERE id=$2`, otherCluster, host)
	mustExec(`UPDATE host_connections SET cluster_id=$2 WHERE id=$1`, peer, otherCluster)
	req := &CrossClusterInput{Source: host, Target: peer, VM: vm}
	crossID := compute.NewID()
	expectCross := func(in *CrossClusterInput, want string) {
		t.Helper()
		state, e := service.CrossCluster(ctx, actor, crossID, in)
		if e != nil || state != want {
			t.Fatalf("federation state %s expected %s: %v", state, want, e)
		}
	}
	live = false
	expectCross(req, "queued")
	must(service.advanceCrossCluster(ctx))
	expectCross(nil, "rejected")
	live = true
	lost = true
	crossID = compute.NewID()
	expectCross(req, "queued")
	must(service.advanceCrossCluster(ctx))
	expectCross(nil, "transferring")
	must(service.advanceCrossCluster(ctx))
	expectCross(nil, "paused")
	expectCross(req, "queued")
	must(service.advanceCrossCluster(ctx))
	expectCross(nil, "completed")
	mustExec(`UPDATE host_connections SET cluster_id=$2 WHERE id=$1`, peer, cluster)
	t.Log("verified live-only federated transfer and lost receipt recovery")
	live = true
	pinned := "00000000-0000-4000-8000-000000000001"
	for _, action := range []string{"migrate", "maintenance"} {
		in := RolloutApproval{ID: compute.NewID(), Action: action, Source: host, Target: peer, VM: vm, Approved: true}
		if action == "maintenance" {
			mustExec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,'vm',$2,'{"status":"running"}',now())`, peer, pinned)
			in.Source = peer
			in.Target = ""
			in.VM = ""
		}
		must(service.ChangeRollout(ctx, actor, cluster, in))
		advance("running", "migrating", 0)
		advance("running", "activating", 0)
		advance("running", "verifying", 0)
		mustExec(`UPDATE host_resources SET observed_state=CASE WHEN host_id=$1 THEN '{"status":"stopped"}'::jsonb ELSE '{"status":"running"}'::jsonb END,observed_at=clock_timestamp() WHERE external_id=$2`, in.Source, vm)
		advance("running", "moved", 0)
		if action == "migrate" {
			advance("completed", "moved", 0)
			continue
		}
		advance("paused", "no_target", 0)
		mustExec(`UPDATE host_resources SET observed_state='{"status":"stopped"}' WHERE external_id=$1`, pinned)
		must(service.ChangeRollout(ctx, actor, cluster, RolloutApproval{ID: in.ID, Action: "resume", Approved: true}))
		advance("paused", "maintenance", 0)
		admission := func() error {
			return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				return checkRolloutAdmission(ctx, tx, actor.OrganizationID, peer, compute.NewID())
			})
		}
		if !errors.Is(admission(), ErrConflict) {
			t.Fatal("admitted placement during maintenance")
		}
		must(service.ChangeRollout(ctx, actor, cluster, RolloutApproval{ID: in.ID, Action: "cancel", Approved: true}))
		must(admission())
	}
	mustExec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
 SELECT id,'host',agent_id::text,jsonb_build_object('totalMemory',8589934592,'memoryBytes',CASE WHEN id=$1 THEN 7516192768 ELSE 1073741824 END),now() FROM host_connections WHERE cluster_id=$2
 ON CONFLICT(host_id,kind,external_id) DO UPDATE SET observed_state=excluded.observed_state,observed_at=now(),present=true`, host, cluster)
	mustExec(`UPDATE host_resources SET observed_state=observed_state||'{"totalMemory":1073741824}' WHERE external_id=$1`, vm)
	mustExec(`INSERT INTO cluster_policy(cluster_id,actor_id,reserve_mib,evacuate_hardware) VALUES($1,$2,512,true)`, cluster, actor.ID)
	var choice decision
	evaluate := func(reason string) {
		mustExec(`UPDATE cluster_policy SET checked_at='-infinity' WHERE cluster_id=$1`, cluster)
		must(service.evaluatePolicy(ctx))
		must(db.QueryRow(ctx, `SELECT decision FROM cluster_policy WHERE cluster_id=$1`, cluster).Scan(&choice))
		if choice.Reason != reason {
			t.Fatalf("expected %s got %+v", reason, choice)
		}
	}
	evaluate("balance")
	if choice.Operation != "" || choice.Target != peer {
		t.Fatal(choice)
	}
	mustExec(`UPDATE cluster_policy SET mode='automatic',next_move=now()+interval '1 hour' WHERE cluster_id=$1`, cluster)
	evaluate("cooldown")
	mustExec(`UPDATE cluster_policy SET next_move='-infinity' WHERE cluster_id=$1`, cluster)
	evaluate("balance")
	if choice.Operation == "" {
		t.Fatal("automatic mode did not move")
	}
	advance("running", "migrating", 0)
	advance("running", "activating", 0)
	advance("running", "verifying", 0)
	mustExec(`UPDATE host_resources SET observed_state=observed_state||CASE WHEN host_id=$1 THEN '{"status":"stopped"}'::jsonb ELSE '{"status":"running"}'::jsonb END,observed_at=clock_timestamp() WHERE external_id=$2`, host, vm)
	advance("running", "moved", 0)
	advance("completed", "moved", 0)
	mustExec(`UPDATE host_resources SET observed_state=observed_state||CASE WHEN host_id=$1 THEN '{"status":"running"}'::jsonb ELSE '{"status":"stopped"}'::jsonb END,observed_at=clock_timestamp() WHERE external_id=$2`, host, vm)
	mustExec(`UPDATE cluster_policy SET mode='automatic',reserve_mib=8192 WHERE cluster_id=$1`, cluster)
	mustExec(`SELECT apply_alert_observation($1,$2,$3,'raid.degraded','critical','lab RAID',true)`, actor.OrganizationID, host, compute.NewID())
	evaluate("capacity_or_compatibility")
	mustExec(`UPDATE cluster_policy SET reserve_mib=512 WHERE cluster_id=$1`, cluster)
	evaluate("hardware")
	if choice.Operation == "" {
		t.Fatal("no proactive evacuation")
	}
	advance("running", "migrating", 0)
	advance("running", "activating", 0)
	advance("running", "verifying", 0)
	mustExec(`UPDATE host_resources SET observed_state=CASE WHEN host_id=$1 THEN '{"status":"stopped"}'::jsonb ELSE '{"status":"running"}'::jsonb END,observed_at=clock_timestamp() WHERE external_id=$2`, host, vm)
	advance("running", "moved", 0)
	advance("completed", "moved", 0)

}
