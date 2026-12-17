package api

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestHostSupportBundleExport(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_SUPPORT_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	must(migrations.Apply(ctx, db, log))
	authService, err := auth.New(db, "", bytes.Repeat([]byte{27}, 32), nil)
	must(err)
	server := &Server{origin: "https://support.example.test", log: log, db: db, auth: authService, inventory: inventory.New(db, nil, nil, time.Minute)}
	handler := server.Handler()

	const marker = "support-test-private-marker"
	newOrganization := func() (org, site string) {
		t.Helper()
		must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ($1) RETURNING id::text",
			"Support "+compute.NewID()).Scan(&org))
		must(db.QueryRow(ctx, "INSERT INTO datacenters (organization_id, name) VALUES ($1,'Test') RETURNING id::text",
			org).Scan(&site))
		return org, site
	}
	newSession := func(org, role string) (user, token string) {
		t.Helper()
		must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			org, compute.NewID()+"@example.test").Scan(&user))
		_, err := db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)",
			user, role, org)
		must(err)
		raw := make([]byte, 32)
		_, err = rand.Read(raw)
		must(err)
		digest := sha256.Sum256(raw)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,$3)",
			digest[:], user, time.Now().Add(time.Hour))
		must(err)
		return user, base64.RawURLEncoding.EncodeToString(raw)
	}
	org, site := newOrganization()
	foreignOrg, _ := newOrganization()
	user, operator := newSession(org, "infrastructure-operator")
	_, viewer := newSession(org, "read-only")
	_, outsider := newSession(foreignOrg, "super-admin")
	host, otherHost, vmID, otherVM, jobID, otherJob := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	for _, hostID := range []string{host, otherHost} {
		_, err = db.Exec(ctx, `INSERT INTO host_connections (id, organization_id, datacenter_id, agent_id, name, endpoint, hostname,
			version, kernel, capabilities, status, last_attempt, last_contact) VALUES
			($1,$2,$3,$4,$5,$6,$5,'0.1.0-dev.134',$7,$8,'unreachable',now(),now())`, hostID, org, site, compute.NewID(),
			marker, "https://"+marker+".test/"+hostID, "6.12.3-"+marker,
			map[string]any{"installationRole": "compute", "kvmDevice": true, "bootUpdates": true, "isoMedia": []string{marker},
				"qemu": map[string]any{"available": true, "version": marker}})
		must(err)
		_, err = db.Exec(ctx, "INSERT INTO host_credentials (host_id,ciphertext) VALUES ($1,$2)", hostID, []byte(marker))
		must(err)
	}
	for _, fixture := range []struct{ host, vm, job string }{{host, vmID, jobID}, {otherHost, otherVM, otherJob}} {
		_, err = db.Exec(ctx, `INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, fixture.host, fixture.vm,
			map[string]any{"name": marker, "status": "failed", "isoPath": marker, "totalMemory": 1073741824,
				"networkVlan": 123, "guestFirmware": map[string]any{"mode": "uefi"}})
		must(err)
		_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status,result,error_code,created_at)
			VALUES ($1,$2,$3,$4,'vm.power',$5,'failed',$6,$7,now()-interval '2 days')`, fixture.job, org, user, fixture.host,
			map[string]string{"vmId": fixture.vm, "token": marker}, map[string]string{"password": marker}, marker)
		must(err)
		_, err = db.Exec(ctx, `INSERT INTO job_events (job_id,status,detail,occurred_at) VALUES
			($1,'failed','vm_start_failed',now()), ($1,'retrying',$2,now()-interval '1 minute'),
			($1,'queued','',now()-interval '2 days')`, fixture.job, marker)
		must(err)
	}

	storageID := compute.NewID()
	_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status)
		VALUES ($1,$2,$3,$4,'storage.local.change',$5,'failed')`, storageID, org, user, host, map[string]string{"disk": marker})
	must(err)
	_, err = db.Exec(ctx, `INSERT INTO job_events (job_id,status,detail,occurred_at) VALUES
		($1,'failed','local_datastore_disk_changed',now()-interval '2 minutes'),
		($1,'retrying',$2,now()-interval '3 minutes')`, storageID, "local_datastore_disk_changed"+marker)
	must(err)

	request := func(hostID, token string, withCSRF bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+hostID+"/support-bundle", nil)
		req.Header.Set("Origin", server.origin)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: server.cookieName(), Value: token})
		}
		if withCSRF {
			req.Header.Set("X-CSRF-Token", authService.CSRFToken(token))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got status %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
		return rec
	}
	request(host, "", false, http.StatusUnauthorized)
	request(host, viewer, true, http.StatusForbidden)
	request(host, operator, false, http.StatusForbidden)
	request(host, outsider, true, http.StatusNotFound)
	request("invalid", operator, true, http.StatusNotFound)
	res := request(host, operator, true, http.StatusOK)
	if h := res.Header(); h.Get("Content-Type") != "application/zip" || h.Get("Cache-Control") != "no-store" ||
		h.Get("Content-Disposition") != `attachment; filename="BBHyper-support-`+host+`.zip"` {
		t.Fatalf("incorrect download headers: %v", h)
	}
	zipFile, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
	must(err)
	files := make(map[string][]byte)
	for _, entry := range zipFile.File {
		r, err := entry.Open()
		must(err)
		data, err := io.ReadAll(r)
		must(err)
		must(r.Close())
		for _, forbidden := range []string{marker, otherHost, otherVM, otherJob, user, operator} {
			if strings.Contains(entry.Name, forbidden) || bytes.Contains(data, []byte(forbidden)) {
				t.Fatalf("private or unrelated value found in %s", entry.Name)
			}
		}
		files[entry.Name] = data
	}
	if len(zipFile.File) != 4 || len(files) != 4 {
		t.Fatalf("incorrect number of files: %v", files)
	}
	for file, required := range map[string][]string{
		"manifest.json":  {`"schema": 1`, `"eventsTruncated": false`},
		"host.json":      {host, "0.1.0-dev.134", "6.12.3", "unreachable", "compute"},
		"resources.json": {vmID, `"memoryBytes": 1073741824`, `"vlan": 123`, `"guestFirmware": "uefi"`, `"stale": true`},
		"timeline.json":  {vmID, jobID, "vm_start_failed", "vm.power", storageID, "storage.local.change"},
	} {
		if !json.Valid(files[file]) {
			t.Fatalf("%s is missing or invalid JSON", file)
		}
		for _, value := range required {
			if !bytes.Contains(files[file], []byte(value)) {
				t.Fatalf("%s does not contain %q: %s", file, value, files[file])
			}
		}
	}
	var timeline []struct{ Status, Code string }
	must(json.Unmarshal(files["timeline.json"], &timeline))
	if len(timeline) != 4 || timeline[0].Status != "failed" || timeline[0].Code != "vm_start_failed" ||
		timeline[1].Status != "retrying" || timeline[1].Code != "" ||
		timeline[2].Code != "local_datastore_disk_changed" || timeline[3].Code != "" {
		t.Fatalf("incorrect diagnostic timeline: %+v", timeline)
	}
	var count int
	must(db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE organization_id=$1 AND actor_id=$2
		AND subject_id=$3 AND action='host.support.download' AND result='success'`, org, user, host).Scan(&count))
	if count != 1 {
		t.Fatalf("got %d successful download audit entries, want 1", count)
	}
}
