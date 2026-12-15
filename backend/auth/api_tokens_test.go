package auth

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/migrations"
)

func TestScopedAPITokens(t *testing.T) {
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
	service := &Service{db: db}
	exec := func(sql string, args ...any) { t.Helper(); _, err := db.Exec(ctx, sql, args...); must(err) }
	owner := func() User {
		var user User
		must(db.QueryRow(ctx, `WITH org AS (INSERT INTO organizations(name) VALUES ('API test') RETURNING id)
 INSERT INTO users(organization_id,email,password_hash) SELECT id,id::text||'@example.org','test' FROM org
 RETURNING id::text,organization_id::text`).Scan(&user.ID, &user.OrganizationID))
		exec("INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES ($1,'super-admin','organization',$2)", user.ID, user.OrganizationID)
		user.Permissions = append([]string{ManageAPITokens}, readScopes...)
		return user
	}
	actor, other := owner(), owner()
	read := func(secret, scope string) {
		t.Helper()
		got, err := service.APITokenUser(ctx, secret)
		if scope == "" {
			if !errors.Is(err, ErrSession) {
				t.Fatalf("expected rejected token, got %v", err)
			}
			return
		}
		must(err)
		if got.OrganizationID != actor.OrganizationID || got.ID != actor.ID || len(got.Permissions) != 1 || !got.Can(scope) {
			t.Fatal("wrong owner or scope")
		}
	}
	item, secret, err := service.CreateAPIToken(ctx, actor, "list", "inventory.read", 1)
	must(err)
	spare, second, err := service.CreateAPIToken(ctx, actor, "history", "tasks.read", 365)
	must(err)
	read(secret, "inventory.read")
	read(second, "tasks.read")
	read(secret+"x", "")
	read("bbhmt_"+secret[6:], "")
	listed, err := service.ListAPITokens(ctx, other)
	must(err)
	if len(listed) != 0 || !errors.Is(service.RevokeAPIToken(ctx, other, item.ID), ErrMetricTokenMissing) {
		t.Fatal("cross-organization token access")
	}
	exec("UPDATE users SET disabled_at=now() WHERE id=$1", actor.ID)
	read(secret, "")
	exec("UPDATE users SET disabled_at=NULL WHERE id=$1", actor.ID)
	exec("UPDATE role_assignments SET role_id='read-only' WHERE user_id=$1", actor.ID)
	read(secret, "")
	if _, _, err := service.CreateAPIToken(ctx, actor, "stale", "inventory.read", 1); !errors.Is(err, ErrTokenScope) {
		t.Fatal("stale role created token")
	}
	exec("UPDATE role_assignments SET role_id='super-admin' WHERE user_id=$1", actor.ID)
	read(secret, "inventory.read")
	for range 2 {
		must(service.RevokeAPIToken(ctx, actor, item.ID))
	}
	read(secret, "")
	read(second, "tasks.read")
	exec("UPDATE api_tokens SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1", spare.ID)
	read(second, "")
	var audits int
	must(db.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE actor_id=$1 AND action IN ('auth.api_token.create','auth.api_token.revoke')", actor.ID).Scan(&audits))
	if audits != 3 {
		t.Fatalf("expected 3 audit entries, got %d", audits)
	}
}
