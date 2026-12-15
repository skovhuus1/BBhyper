package jobs

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestBackupReplacementConsent(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, sql, args...).Scan(&result))
		return result
	}
	org := id("INSERT INTO organizations(name) VALUES ('restore lab') RETURNING id::text")
	site := id("INSERT INTO datacenters(organization_id,name) VALUES ($1,'restore') RETURNING id::text", org)
	actor := auth.User{OrganizationID: org, ID: id("INSERT INTO users(organization_id,email,password_hash) VALUES ($1,'restore-'||gen_random_uuid()::text||'@example.org','test') RETURNING id::text", org), Permissions: []string{RestoreBackupPermission, DeleteDiskPermission}}
	host := id(`INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
 VALUES ($1,$2,gen_random_uuid(),'Restore host','https://restore.invalid','fixture','1','6.12','{"vmRestore":true,"vmRestoreReplacement":true}','reachable',now(),now()) RETURNING id::text`, org, site)
	vm := compute.NewID()
	revision := strings.Repeat("a", 64)
	id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
 VALUES ($1,'vm',$2,jsonb_build_object('status','stopped','name','Restore fixture','configurationRevision',$3::text),now()) RETURNING id::text`, host, vm, revision)
	s := &Service{db: db}
	request := backup.RestoreRequest{VMID: vm, ConfirmName: "Restore fixture", ReplaceRevision: revision,
		VerificationRequest: backup.VerificationRequest{RepositoryID: compute.NewID(), PointID: compute.NewID(), ManifestSHA256: strings.Repeat("c", 64)}}
	job := compute.NewID()
	defer func() {
		_, err := db.Exec(ctx, "DELETE FROM jobs WHERE id=$1 AND host_id=$2", job, host)
		must(err)
	}()
	reject := func(user auth.User, r backup.RestoreRequest, want error) {
		t.Helper()
		if _, err := s.SubmitBackupRestore(ctx, user, host, job, r); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	for _, p := range actor.Permissions {
		limited := actor
		limited.Permissions = []string{p}
		reject(limited, request, ErrDeleteDiskPermission)
	}
	changed := agent.VMError{Code: "backup_restore_target_changed"}
	bad := request
	bad.ConfirmName = ""
	reject(actor, bad, ErrInvalid)
	bad.ConfirmName = "Other VM"
	reject(actor, bad, changed)
	bad = request
	bad.VMID = compute.NewID()
	reject(actor, bad, changed)
	bad = request
	bad.ReplaceRevision = strings.Repeat("b", 64)
	reject(actor, bad, changed)
	setState := func(state string) {
		t.Helper()
		_, err := db.Exec(ctx, `UPDATE host_resources SET observed_state=observed_state || $3::jsonb WHERE host_id=$1 AND external_id=$2`, host, vm, state)
		must(err)
	}
	setState(`{"status":"running"}`)
	reject(actor, request, agent.VMError{Code: "backup_restore_target_running"})
	setState(`{"status":"stopped","protection":{"delete":true}}`)
	reject(actor, request, agent.VMError{Code: "backup_restore_target_protected"})
	if n := id("SELECT count(*)::text FROM jobs WHERE host_id=$1", host); n != "0" {
		t.Fatal("rejected request enqueued a job")
	}
	setState(`{"protection":{"delete":false}}`)
	for range 2 {
		got, err := s.SubmitBackupRestore(ctx, actor, host, job, request)
		must(err)
		if got.ID != job || got.Status != "queued" {
			t.Fatal("missing queued restore")
		}
	}
	reject(actor, bad, ErrConflict)
	if n := id("SELECT count(*)::text FROM jobs WHERE host_id=$1", host); n != "1" {
		t.Fatal("duplicate replacement")
	}
}
