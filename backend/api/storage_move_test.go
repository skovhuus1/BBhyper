package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestLiveStorageMovePermissions(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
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
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(migrations.Apply(ctx, db, logger))
	var org string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Live storage move API') RETURNING id::text").Scan(&org))
	authentication, err := auth.New(db, "", make([]byte, 32), nil)
	must(err)
	s := &Server{db: db, auth: authentication, log: logger, origin: "https://bbhyper.example.test",
		jobs: jobs.New(db, nil, nil, nil, nil, nil, nil, nil)}
	handler := s.Handler()
	for _, role := range []string{"super-admin", "cluster-admin", "storage-admin", "read-only"} {
		t.Run(role, func(t *testing.T) {
			var account string
			if err := db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
				org, compute.NewID()+"@example.test").Scan(&account); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)`,
				account, role, org); err != nil {
				t.Fatal(err)
			}
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(raw)
			if _, err := db.Exec(ctx, `INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,now()+interval '1 hour')`,
				digest[:], account); err != nil {
				t.Fatal(err)
			}
			token := base64.RawURLEncoding.EncodeToString(raw)
			canLive := role == "cluster-admin" || role == "super-admin"
			for _, endpoint := range []struct {
				path   string
				status int
			}{
				{"/api/v1/hosts/unknown/vms/unknown/live-storage-moves", http.StatusBadRequest},
				{"/api/v1/jobs/unknown/resume-vm-live-storage-move", http.StatusNotFound},
				{"/api/v1/jobs/unknown/cancel-vm-live-storage-move", http.StatusNotFound},
			} {
				request := httptest.NewRequest(http.MethodPost, endpoint.path, strings.NewReader("{}"))
				request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: token})
				request.Header.Set("Origin", s.origin)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("X-CSRF-Token", authentication.CSRFToken(token))
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				want := http.StatusForbidden
				if canLive {
					want = endpoint.status
				}
				if response.Code != want {
					t.Fatalf("%s returned %d, want %d: %s", endpoint.path, response.Code, want, response.Body)
				}
			}
		})
	}
}
