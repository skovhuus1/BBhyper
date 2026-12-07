package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/migrations"
)

func TestLocalAccountDirectory(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_BACKUP_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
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
	must(migrations.Apply(ctx, db, log))
	authentication, err := auth.New(db, "", bytes.Repeat([]byte{27}, 32), nil)
	must(err)
	server := &Server{auth: authentication, log: log, origin: "https://accounts.test"}
	handler := server.Handler()
	organization := func() string {
		t.Helper()
		var org string
		must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Test directory') RETURNING id::text").Scan(&org))
		return org
	}
	user := func(org, role string) (string, string) {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash)
			VALUES ($1,gen_random_uuid()::text || '@example.test','test') RETURNING id::text`, org).Scan(&id))
		_, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
			VALUES ($1,$2,'organization',$3)`, id, role, org)
		must(err)
		token := make([]byte, 32)
		_, err = rand.Read(token)
		must(err)
		digest := sha256.Sum256(token)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,$3)",
			digest[:], id, time.Now().Add(time.Hour))
		must(err)
		return id, base64.RawURLEncoding.EncodeToString(token)
	}
	org := organization()
	admin, adminToken := user(org, "super-admin")
	_, auditToken := user(org, "auditor")
	foreign, foreignToken := user(organization(), "super-admin")

	call := func(method, path, session string, input any, csrf bool, status int) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		must(err)
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Origin", server.origin)
		request.Header.Set("Content-Type", "application/json")
		if session != "" {
			request.AddCookie(&http.Cookie{Name: server.cookieName(), Value: session})
		}
		if csrf {
			request.Header.Set("X-CSRF-Token", authentication.CSRFToken(session))
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}

	const directory = "/api/v1/identity/users"
	newUsername := "directory-" + admin[:8]
	password := "test account password"
	input := auth.CreateAccountInput{Username: newUsername, Password: password, RoleID: "read-only"}
	call(http.MethodGet, directory, "", nil, false, http.StatusUnauthorized)
	call(http.MethodPost, directory, auditToken, input, true, http.StatusForbidden)
	call(http.MethodPost, directory, adminToken, input, false, http.StatusForbidden)

	var created struct{ ID string }
	must(json.Unmarshal(call(http.MethodPost, directory, adminToken, input, true, http.StatusCreated), &created))
	call(http.MethodPost, directory, adminToken, input, true, http.StatusConflict)
	token, err := authentication.Login(ctx, newUsername, password)
	must(err)

	filter := directory + "?search=" + newUsername
	var listing auth.AccountDirectory
	must(json.Unmarshal(call(http.MethodGet, filter, auditToken, nil, false, http.StatusOK), &listing))
	if listing.Total != 1 || len(listing.Accounts) != 1 || listing.Accounts[0].ID != created.ID ||
		len(listing.Accounts[0].Roles) != 1 || listing.Accounts[0].Roles[0] != "read-only" || !listing.Accounts[0].Active ||
		listing.Accounts[0].LastLogin == nil || len(listing.Roles) == 0 {
		t.Fatalf("unexpected organization listing: %+v", listing)
	}
	must(json.Unmarshal(call(http.MethodGet, filter, foreignToken, nil, false, http.StatusOK), &listing))
	if listing.Total != 0 || len(listing.Accounts) != 0 {
		t.Fatalf("the directory showed an account in a different organization: %+v", listing)
	}

	disabled := false
	enabled := true
	disable := auth.ChangeAccountInput{Active: &disabled}
	path := directory + "/" + created.ID
	call(http.MethodPatch, directory+"/"+foreign, adminToken, disable, true, http.StatusNotFound)
	call(http.MethodPatch, directory+"/"+admin, adminToken, disable, true, http.StatusConflict)
	call(http.MethodPatch, path, auditToken, disable, true, http.StatusForbidden)
	call(http.MethodPatch, path, adminToken, auth.ChangeAccountInput{RoleID: "network-admin"}, true, http.StatusNoContent)
	account, err := authentication.CurrentUser(ctx, token)
	must(err)
	if !account.Can("network.portgroups.manage") {
		t.Fatal("an existing session did not acquire the new role permissions")
	}
	call(http.MethodPatch, path, adminToken, disable, true, http.StatusNoContent)
	if _, err := authentication.Login(ctx, newUsername, password); !errors.Is(err, auth.ErrCredentials) {
		t.Fatalf("the disabled account could sign in: %v", err)
	}
	call(http.MethodPatch, path, adminToken, auth.ChangeAccountInput{Active: &enabled}, true, http.StatusNoContent)
	if _, err := authentication.CurrentUser(ctx, token); !errors.Is(err, auth.ErrSession) {
		t.Fatalf("re-enabling revived a revoked session: %v", err)
	}
	_, err = authentication.Login(ctx, newUsername, password)
	must(err)

	var audited int
	must(db.QueryRow(ctx, `SELECT count(DISTINCT action) FROM audit_logs WHERE organization_id=$1
		AND actor_id=$2 AND subject_id=$3 AND result='success' AND action LIKE 'auth.user.%'`,
		org, admin, created.ID).Scan(&audited))
	if audited != 4 {
		t.Fatalf("expected all local user changes to be audited, got %d", audited)
	}
}
