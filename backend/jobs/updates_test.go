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

	"github.com/jackc/pgx/v5/pgxpool"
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
