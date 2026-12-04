package jobs

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestScheduledBackupChecks(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_BACKUP_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config, err := pgxpool.ParseConfig(dsn)
	must(err)
	admin, err := pgxpool.NewWithConfig(ctx, config)
	must(err)
	defer admin.Close()
	schema := "bbh_backup_check_" + strings.ReplaceAll(compute.NewID(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+identifier)
	must(err)
	defer func() {
		cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
		defer finish()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("remove backup schedule test schema: %v", err)
		}
	}()
	isolated := config.Copy()
	// Other integration tests may run job workers against the shared database.
	isolated.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, isolated)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	var owner auth.User
	var host string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Check schedules') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
		owner.OrganizationID, compute.NewID()+"@example.test").Scan(&owner.ID))
	_, err = db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,'backup-admin','organization',$2)",
		owner.ID, owner.OrganizationID)
	must(err)
	must(db.QueryRow(ctx, `WITH location AS (
		INSERT INTO datacenters (organization_id,name) VALUES ($1,'Test') RETURNING id)
		INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		SELECT $1,id,gen_random_uuid(),'Test','https://fixture.invalid','fixture','0.1.0','6.12',
			'{"vmBackupCheck":true,"vmBackupCheckSchedule":true}','reachable',now(),now() FROM location RETURNING id::text`,
		owner.OrganizationID).Scan(&host))
	service := &Service{db: db}
	repository, vm := compute.NewID(), compute.NewID()
	settings := backup.RestoreCheckSettings{TimeoutSeconds: 30, Application: "/bin/check", Arguments: []string{"ready"}}
	future := time.Now().Add(time.Hour)
	input := BackupCheckScheduleInput{Enabled: true, IntervalHours: 24, NextRunAt: &future, RestoreCheckSettings: settings}
	schedule, err := service.SaveBackupCheckSchedule(ctx, owner, host, repository, vm, input)
	must(err)
	point := backup.PointSummary{ID: compute.NewID(), VMID: vm, Readable: true, CreatedAt: &future,
		ManifestSHA256: strings.Repeat("a", 64), VirtualBytes: 512}
	wantedQuery := backup.CatalogQuery{RepositoryID: repository, VMID: vm, Limit: 1}
	points := []backup.PointSummary{}
	var calls int
	lookup := func(_ context.Context, org, node string, query backup.CatalogQuery) (backup.Catalog, error) {
		calls++
		if org != owner.OrganizationID || node != host || query != wantedQuery {
			t.Errorf("schedule requested an unrelated catalog: %s %s %+v", org, node, query)
		}
		return backup.Catalog{RepositoryID: repository, Points: points}, nil
	}
	process := func(want bool) {
		t.Helper()
		processed, err := service.processNextBackupCheckSchedule(ctx, lookup)
		must(err)
		if processed != want {
			t.Fatalf("processed %t, want %t", processed, want)
		}
	}
	load := func() BackupCheckSchedule {
		t.Helper()
		result, err := service.BackupCheckSchedules(ctx, owner.OrganizationID, host)
		must(err)
		if len(result) != 1 {
			t.Fatalf("unexpected schedules: %+v", result)
		}
		return result[0]
	}
	placedJobs := func(want int) {
		t.Helper()
		var count int
		must(db.QueryRow(ctx, "SELECT count(*) FROM backup_check_schedule_runs WHERE schedule_id=$1", schedule.ID).Scan(&count))
		if count != want {
			t.Fatalf("scheduled checks count %d, want %d", count, want)
		}
	}
	setDue := func() time.Time {
		t.Helper()
		var due time.Time
		must(db.QueryRow(ctx, `UPDATE backup_check_schedules
			SET next_run_at=now()-interval '2 hours',available_at=now()-interval '1 second'
			WHERE id=$1 RETURNING next_run_at`, schedule.ID).Scan(&due))
		return due
	}
	process(false)
	due := setDue()
	process(true)
	if skipped := load(); skipped.LastOutcome != "no_backup" || !skipped.NextRunAt.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("empty repository did not keep its cadence: %+v", skipped)
	}
	points = []backup.PointSummary{point}
	due = setDue()
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	must(err)
	beforeOffline := calls
	process(true)
	if waiting := load(); waiting.LastOutcome != "host_unavailable" || !waiting.NextRunAt.Equal(due) || calls != beforeOffline {
		t.Fatalf("schedule looked up a backup on an offline host or advanced its due time: %+v", waiting)
	}
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='reachable' WHERE id=$1", host)
	must(err)
	due = setDue()
	manual, err := service.SubmitBackupCheck(ctx, owner, host, compute.NewID(), backup.RestoreCheckRequest{
		VerificationRequest:  backup.VerificationRequest{RepositoryID: repository, PointID: point.ID, ManifestSHA256: point.ManifestSHA256},
		RestoreCheckSettings: settings,
	})
	must(err)
	process(true)
	if busy := load(); busy.LastOutcome != "host_busy" || !busy.NextRunAt.Equal(due) || busy.LastJobID != "" {
		t.Fatalf("busy host lost or advanced its due time: %+v", busy)
	}
	placedJobs(0)
	process(false)
	_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", manual.ID)
	must(err)
	_, err = db.Exec(ctx, `UPDATE backup_check_schedules SET available_at=now()-interval '1 second',
		lease_token=gen_random_uuid(),lease_until=now()-interval '1 second' WHERE id=$1`, schedule.ID)
	must(err)
	process(true)
	queued := load()
	if queued.LastOutcome != "queued" || queued.LastJobStatus != "queued" || !queued.NextRunAt.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("recovered schedule did not queue a check: %+v", queued)
	}
	placedJobs(1)
	var request backup.RestoreCheckRequest
	job, err := service.Get(ctx, owner.OrganizationID, queued.LastJobID)
	must(err)
	must(json.Unmarshal(job.Request, &request))
	if job.Kind != CheckBackup || request.PointID != point.ID || request.ManifestSHA256 != point.ManifestSHA256 ||
		request.Application != settings.Application || len(request.Arguments) != 1 || request.Arguments[0] != "ready" {
		t.Fatalf("scheduled job did not retain the recovery point and test settings: %+v", request)
	}
	_, err = db.Exec(ctx, `UPDATE jobs SET status='failed',error_code='backup_check_application_failed' WHERE id=$1`, queued.LastJobID)
	must(err)
	setDue()
	process(true)
	if replay := load(); replay.LastOutcome != "already_checked" || replay.LastJobStatus != "failed" ||
		replay.LastJobError != "backup_check_application_failed" {
		t.Fatalf("schedule repeated a point or hid its result: %+v", replay)
	}
	placedJobs(1)

	nextPoint := point
	nextPoint.ID = compute.NewID()
	points = []backup.PointSummary{nextPoint}
	setDue()
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := service.processNextBackupCheckSchedule(ctx, func(ctx context.Context, _, _ string, _ backup.CatalogQuery) (backup.Catalog, error) {
			close(started)
			select {
			case <-ctx.Done():
				return backup.Catalog{}, ctx.Err()
			case <-release:
				return backup.Catalog{RepositoryID: repository, Points: points}, nil
			}
		})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	process(false)
	input.Enabled, input.NextRunAt, input.Revision = false, nil, load().Revision
	paused, err := service.SaveBackupCheckSchedule(ctx, owner, host, repository, vm, input)
	must(err)
	close(release)
	must(<-done)
	placedJobs(1)
	process(false)
	input.Enabled, input.Revision = true, paused.Revision
	_, err = service.SaveBackupCheckSchedule(ctx, owner, host, repository, vm, input)
	must(err)
	process(true)
	placedJobs(2)

	_, err = db.Exec(ctx, "UPDATE users SET disabled_at=now() WHERE id=$1", owner.ID)
	must(err)
	setDue()
	before := calls
	process(true)
	if revoked := load(); revoked.Enabled || revoked.LastOutcome != "authorization_revoked" || calls != before {
		t.Fatalf("schedule ran after authorization was revoked: %+v", revoked)
	}
}
