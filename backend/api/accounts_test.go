package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/config"
	"virtualization-platform/backend/jobs"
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
	server := &Server{auth: authentication, db: db, log: log, origin: "https://accounts.test"}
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
	if os.Getenv("BBHYPER_TEST_ACME_CONTAINER") == "1" {
		server.secure = true
		server.origin = "https://panel.example.test"
		listener, err := net.Listen("tcp", "127.0.0.1:8080")
		must(err)
		defer listener.Close()
		proxy := http.NewServeMux()
		proxy.Handle("/api/", server.Handler())
		proxy.HandleFunc("/health/test", func(w http.ResponseWriter, r *http.Request) {
			if err := os.WriteFile("/tmp/request-started", nil, 0600); err != nil {
				http.Error(w, "fixture", 500)
				return
			}
			for i := 0; i < 500; i++ {
				if _, err := os.Stat("/finish"); err == nil {
					io.WriteString(w, "session preserved")
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			http.Error(w, "timeout", 504)
		})
		api := http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
		defer api.Close()
		go api.Serve(listener)
		client := http.Client{Timeout: time.Second * 15, Transport: &http.Transport{DisableKeepAlives: true}}
		check := func() {
			req, err := http.NewRequestWithContext(ctx, "GET", server.origin+"/api/v1/session", nil)
			must(err)
			req.AddCookie(&http.Cookie{Name: server.cookieName(), Value: adminToken})
			resp, err := client.Do(req)
			must(err)
			defer resp.Body.Close()
			var result sessionResponse
			must(json.NewDecoder(resp.Body).Decode(&result))
			if resp.StatusCode != 200 || result.User == nil || result.User.ID != admin || result.CSRFToken != authentication.CSRFToken(adminToken) {
				t.Fatal("panel session lost after TLS replacement")
			}
		}
		check()
		must(os.WriteFile("/tmp/session-ready", nil, 0600))
		for _, marker := range []string{"/finish", "/complete"} {
			for i := 0; i < 1800; i++ {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			_, err = os.Stat(marker)
			must(err)
			check()
		}
		t.Log("verified PostgreSQL panel session across certificate renewal and rollback")
		return
	}
	auditor, auditToken := user(org, "auditor")
	_, readOnlyToken := user(org, "read-only")
	foreignOrg := organization()
	foreign, foreignToken := user(foreignOrg, "super-admin")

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

	t.Run("UpdateAndReviewRoutes", func(t *testing.T) {
		server.jobs = jobs.New(db, nil, nil, nil, nil, nil, nil, nil)
		var id string
		must(db.QueryRow(ctx, `INSERT INTO jobs(id,organization_id,actor_id,kind,request,status)
			VALUES(gen_random_uuid(),$1,$2,'update.download','{}','completed') RETURNING id::text`, org, admin).Scan(&id))
		path := "/api/v1/updates/jobs/" + id
		call(http.MethodGet, path, "", nil, false, http.StatusUnauthorized)
		call(http.MethodGet, path, auditToken, nil, false, http.StatusForbidden)
		call(http.MethodGet, path, foreignToken, nil, false, http.StatusNotFound)
		var job jobs.Job
		must(json.Unmarshal(call(http.MethodGet, path, adminToken, nil, false, http.StatusOK), &job))
		if job.ID != id || job.Status != "completed" {
			t.Fatal("wrong update returned")
		}
		const dashboard = "/api/v1/jobs?view=dashboard&scope=all&page="
		call(http.MethodGet, dashboard+"-1", adminToken, nil, false, http.StatusBadRequest)
		call(http.MethodGet, dashboard+"0&prefix=vm.", adminToken, nil, false, http.StatusBadRequest)
		var page jobs.DashboardPage
		must(json.Unmarshal(call(http.MethodGet, dashboard+"0", adminToken, nil, false, http.StatusOK), &page))
		if len(page.Recent) != 1 || page.Recent[0].ID != id || page.Total != 0 || page.Reviews == nil {
			t.Fatal("dashboard mismatch")
		}
		check := "/api/v1/updates/clusters/" + org + "/preflight"
		input := jobs.MoveCheck{Source: admin, Target: foreign, VM: id}
		call(http.MethodPost, check, adminToken, input, false, http.StatusForbidden)
		call(http.MethodPost, check, auditToken, input, true, http.StatusForbidden)
		call(http.MethodPost, check, adminToken, jobs.MoveCheck{}, true, http.StatusBadRequest)
		call(http.MethodPost, check, adminToken, input, true, http.StatusConflict)
	})
	const directory = "/api/v1/identity/users"
	newUsername := "directory-" + admin[:8]
	password := "test account password"
	input := auth.CreateAccountInput{Username: newUsername, Password: password, RoleID: "read-only"}
	call(http.MethodGet, directory, "", nil, false, http.StatusUnauthorized)
	call(http.MethodPost, directory, auditToken, input, true, http.StatusForbidden)
	call(http.MethodPost, directory, adminToken, input, false, http.StatusForbidden)
	const mirrors = "/api/v1/hosts/invalid-host/network/mirrors"
	call(http.MethodGet, mirrors, "", nil, false, http.StatusUnauthorized)
	call(http.MethodGet, mirrors, readOnlyToken, nil, false, http.StatusForbidden)
	call(http.MethodPost, mirrors+"/preview", auditToken, nil, true, http.StatusForbidden)
	call(http.MethodGet, mirrors, adminToken, nil, false, http.StatusBadRequest)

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

	// Check every built-in role and live grant inheritance.
	{
		var roles []string
		must(db.QueryRow(ctx, "SELECT array_agg(id ORDER BY id) FROM roles WHERE organization_id IS NULL").Scan(&roles))
		if len(roles) < 11 {
			t.Fatal("missing built-in roles", roles)
		}
		for _, role := range roles {
			id, cookie := user(org, role)
			expected := http.StatusForbidden
			if role == "super-admin" || role == "auditor" {
				expected = http.StatusOK
			}
			call(http.MethodGet, directory, cookie, nil, false, expected)
			check := func(withAuditor bool) {
				t.Helper()
				var current sessionResponse
				must(json.Unmarshal(call(http.MethodGet, "/api/v1/session", cookie, nil, false, http.StatusOK), &current))
				var grants []string
				must(db.QueryRow(ctx, `SELECT ARRAY(SELECT DISTINCT permission_id FROM role_permissions
 WHERE role_id=$1 OR ($2 AND role_id='auditor') ORDER BY permission_id)`, role, withAuditor).Scan(&grants))
				if current.User == nil || current.User.ID != id || current.User.OrganizationID != org || !slices.Equal(current.User.Permissions, grants) {
					t.Fatalf("unexpected session grants for %s", role)
				}
			}
			check(false)
			_, err := db.Exec(ctx, "INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,$2,'organization',$3)", id, role, foreignOrg)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
				t.Fatalf("foreign scope for %s: %v", role, err)
			}
			if role == "auditor" {
				continue
			}
			_, err = db.Exec(ctx, "INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,'auditor','organization',$2)", id, org)
			must(err)
			check(true)
			var result auth.AccountDirectory
			must(json.Unmarshal(call(http.MethodGet, directory, cookie, nil, false, http.StatusOK), &result))
			for _, account := range result.Accounts {
				if account.ID == foreign {
					t.Fatal("foreign user visible")
				}
			}
			_, err = db.Exec(ctx, "DELETE FROM role_assignments WHERE user_id=$1 AND role_id='auditor'", id)
			must(err)
			check(false)
			call(http.MethodGet, directory, cookie, nil, false, expected)
		}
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
	if !account.Can("network.portgroups.manage") || !account.Can("network.mirrors.manage") {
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

	const auditPath = "/api/v1/audit"
	call(http.MethodGet, auditPath, "", nil, false, http.StatusUnauthorized)
	call(http.MethodGet, auditPath, readOnlyToken, nil, false, http.StatusForbidden)
	for _, invalid := range []string{"before=invalid", "result=invalid", "search=%00", "search=%FF"} {
		call(http.MethodGet, auditPath+"?"+invalid, auditToken, nil, false, http.StatusBadRequest)
	}
	readAudit := func(query, session string) auditPage {
		t.Helper()
		var result auditPage
		body := call(http.MethodGet, auditPath+query, session, nil, false, http.StatusOK)
		for _, secret := range []string{password, adminToken, auditToken, authentication.CSRFToken(adminToken)} {
			if bytes.Contains(body, []byte(secret)) {
				t.Fatal("an authentication secret was included in the audit response")
			}
		}
		must(json.Unmarshal(body, &result))
		return result
	}
	for _, event := range []struct {
		result, action, actor, target string
	}{
		{"success", "auth.user.create", admin, created.ID},
		{"denied", "auth.user.change", auditor, created.ID},
		{"failed", "auth.user.change", admin, admin},
	} {
		hits := readAudit("?result="+event.result+"&search="+event.target, auditToken)
		found := false
		for _, row := range hits.Entries {
			if row.Action == event.action && row.ActorID == event.actor && row.SubjectID != nil && *row.SubjectID == event.target {
				if row.Result != event.result || row.Actor == "" || row.Subject == nil || row.ID == "" ||
					row.OccurredAt.IsZero() || time.Since(row.OccurredAt) > time.Minute {
					t.Fatalf("incomplete audit entry: %+v", row)
				}
				found = true
			}
		}
		if !found {
			t.Fatalf("missing audit entry for %s / %s", event.action, event.result)
		}
	}
	if result := readAudit("?search="+created.ID, foreignToken); len(result.Entries) != 0 {
		t.Fatal("the audit log exposed entries to another organization")
	}

	_, err = db.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,action,result,occurred_at)
		SELECT $1,$2,'test.audit','details must stay internal',now()
		FROM generate_series(1,51)`, org, admin)
	must(err)
	first := readAudit("?search=test.audit", auditToken)
	if len(first.Entries) != auditPageSize || first.Next == "" {
		t.Fatal("the first page did not return fifty events and a cursor")
	}
	second := readAudit("?search=test.audit&before="+first.Next, auditToken)
	if len(second.Entries) != 1 || second.Next != "" {
		t.Fatalf("unexpected second audit page: %+v", second)
	}
	if first.Entries[0].Result != "recorded" || !first.Entries[0].OccurredAt.Equal(second.Entries[0].OccurredAt) {
		t.Fatal("the audit result exposed internal details or the paging fixture lost its timestamp tie")
	}
	for _, row := range first.Entries {
		if row.ID == second.Entries[0].ID {
			t.Fatal("the same audit event occurred on both pages")
		}

		const rolesPath = "/api/v1/identity/roles"
		roleInput := auth.SaveCustomRoleInput{Name: "Delegated network", Permissions: []string{"users.manage", "network.mirrors.manage"}}
		call(http.MethodPost, rolesPath, auditToken, roleInput, true, http.StatusForbidden)
		call(http.MethodPost, rolesPath, adminToken, roleInput, false, http.StatusForbidden)
		call(http.MethodPost, rolesPath, adminToken, auth.SaveCustomRoleInput{
			Name: "Elevation", Permissions: []string{auth.ManageRolesPermission},
		}, true, http.StatusBadRequest)
		var custom auth.DirectoryRole
		must(json.Unmarshal(call(http.MethodPost, rolesPath, adminToken, roleInput, true, http.StatusCreated), &custom))
		if !custom.Custom || custom.Revision != 1 || len(custom.Permissions) != 2 {
			t.Fatalf("invalid custom role: %+v", custom)
		}
		call(http.MethodPost, rolesPath, adminToken, roleInput, true, http.StatusConflict)
		roleIDPath := rolesPath + "/" + custom.ID
		revisionInput := map[string]int{"revision": custom.Revision}
		call(http.MethodDelete, roleIDPath, foreignToken, revisionInput, true, http.StatusNotFound)
		call(http.MethodPatch, directory+"/"+foreign, adminToken, auth.ChangeAccountInput{RoleID: custom.ID}, true, http.StatusNotFound)
		call(http.MethodPatch, path, adminToken, auth.ChangeAccountInput{RoleID: custom.ID}, true, http.StatusNoContent)
		memberSession, err := authentication.Login(ctx, newUsername, password)
		must(err)
		call(http.MethodGet, mirrors, memberSession, nil, false, http.StatusBadRequest)
		call(http.MethodDelete, roleIDPath, adminToken, revisionInput, true, http.StatusConflict)
		call(http.MethodPost, directory, memberSession, auth.CreateAccountInput{
			Username: "escalation-" + admin[:8], Password: password, RoleID: "super-admin",
		}, true, http.StatusForbidden)
		call(http.MethodPatch, directory+"/"+admin, memberSession, disable, true, http.StatusForbidden)
		roleInput.Permissions = []string{}
		roleInput.Revision = custom.Revision
		must(json.Unmarshal(call(http.MethodPatch, roleIDPath, adminToken, roleInput, true, http.StatusOK), &custom))
		call(http.MethodPatch, roleIDPath, adminToken, roleInput, true, http.StatusConflict)
		call(http.MethodGet, mirrors, memberSession, nil, false, http.StatusForbidden)
		call(http.MethodPatch, path, adminToken, auth.ChangeAccountInput{RoleID: "read-only"}, true, http.StatusNoContent)
		call(http.MethodDelete, roleIDPath, adminToken, map[string]int{"revision": custom.Revision}, true, http.StatusNoContent)
	}
	if result := readAudit("?before="+first.Next, foreignToken); len(result.Entries) != 0 {
		t.Fatal("the audit cursor exposed entries to another organization")
	}

	// A user without organization grants sees the selected subtree only.
	scoped, scopedCookie := user(org, "read-only")
	_, err = db.Exec(ctx, "DELETE FROM role_assignments WHERE user_id=$1", scoped)
	must(err)
	var dc, cluster, host, vm, otherDC string
	must(db.QueryRow(ctx, "INSERT INTO datacenters(organization_id,name) VALUES($1,'Inventory') RETURNING id::text", org).Scan(&dc))
	must(db.QueryRow(ctx, "INSERT INTO datacenters(organization_id,name) VALUES($1,'Inventory') RETURNING id::text", foreignOrg).Scan(&otherDC))
	must(db.QueryRow(ctx, "INSERT INTO host_clusters(organization_id,datacenter_id,name) VALUES($1,$2,'A') RETURNING id::text", org, dc).Scan(&cluster))
	must(db.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
 VALUES($1,$2,$3,gen_random_uuid(),'Test','https://fixture.invalid','fixture','0.1.0','6.12','{"installationRole":"backup"}','reachable',now(),now()) RETURNING id::text`, org, dc, cluster).Scan(&host))
	t.Run("LocalAgentToken", func(t *testing.T) {
		const path = "/api/v1/nodes/local-token"
		body := map[string]bool{"confirmed": true}
		oldSecure := server.secure
		defer func() { server.localAgent = nil; server.secure = oldSecure }()
		server.secure = false
		call("POST", path, adminToken, body, true, 403)
		server.secure = true
		call("POST", path, adminToken, body, false, 403)
		call("POST", path, auditToken, body, true, 403)
		call("POST", path, adminToken, map[string]bool{"confirmed": false}, true, 400)
		call("POST", path, adminToken, body, true, 409)
		token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
		server.localAgent = &config.LocalAgent{Token: token, Certificate: "test certificate"}
		call("POST", path, adminToken, body, true, 403)
		_, err := db.Exec(ctx, `UPDATE host_connections SET endpoint='https://127.0.0.1:9450' WHERE id=$1`, host)
		must(err)
		defer func() {
			_, err := db.Exec(ctx, `UPDATE host_connections SET endpoint='https://fixture.invalid' WHERE id=$1`, host)
			must(err)
		}()
		call("POST", path, foreignToken, body, true, 403)
		var got map[string]string
		must(json.Unmarshal(call("POST", path, adminToken, body, true, 200), &got))
		if got["token"] != token || got["certificate"] != "test certificate" {
			t.Fatal("missing local pairing details")
		}
		var n int
		must(db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE actor_id=$1 AND subject_id=$2 AND action='node.local-token.view' AND result='approved'`, admin, host).Scan(&n))
		if n != 1 {
			t.Fatal("unexpected local credential audit count", n)
		}
	})
	for _, kind := range []string{"storage", "container", "vm"} {
		must(db.QueryRow(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,$2,'test','{}',now()) RETURNING id::text`, host, kind).Scan(&vm))
	}
	accessPath := directory + "/" + scoped + "/access"
	scope := func(kind, id string, grant bool) auth.InventoryGrant {
		return auth.InventoryGrant{Kind: kind, ID: id, Role: "read-only", Grant: &grant}
	}
	readAccess := func(want int) []auth.InventoryAccess {
		t.Helper()
		var items []auth.InventoryAccess
		must(json.Unmarshal(call("GET", "/api/v1/identity/access", scopedCookie, nil, false, 200), &items))
		if len(items) != want {
			t.Fatalf("inventory got %v, want %d", items, want)
		}
		return items
	}
	readAccess(0)
	call("GET", accessPath, foreignToken, nil, false, 404)
	call("PATCH", accessPath, adminToken, scope("datacenter", otherDC, true), true, 403)
	call("PATCH", accessPath, adminToken, scope("host", host, true), false, 403)
	call("PATCH", accessPath, auditToken, scope("host", host, true), true, 403)
	for _, item := range []struct {
		kind, id string
		n        int
	}{{"datacenter", dc, 7}, {"cluster", cluster, 6}, {"host", host, 5}, {"vm", vm, 1}, {"backup-server", host, 1}} {
		call("PATCH", accessPath, adminToken, scope(item.kind, item.id, true), true, 204)
		for _, entry := range readAccess(item.n) {
			if (entry.Kind == item.kind) != (len(entry.Direct) == 1) || len(entry.Direct)+len(entry.Inherited) != 1 {
				t.Fatal("incorrect inheritance", entry)
			}
		}
		call("GET", "/api/v1/inventory", scopedCookie, nil, false, 403)
		call("PATCH", accessPath, adminToken, scope(item.kind, item.id, false), true, 204)
		readAccess(0)
	}

	// A missing resource must be revocable without exposing its identity
	// in the scoped user's inventory or allowing a new grant.
	call("PATCH", accessPath, adminToken, scope("vm", vm, true), true, 204)
	_, err = db.Exec(ctx, "UPDATE host_resources SET present=false WHERE id=$1", vm)
	must(err)
	readAccess(0)
	var missing []auth.InventoryAccess
	must(json.Unmarshal(call("GET", accessPath, adminToken, nil, false, 200), &missing))
	foundMissing := false
	for _, row := range missing {
		if row.ID == vm && row.Kind == "vm" && row.Unavailable && len(row.Direct) == 1 && len(row.Inherited) == 0 {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatal("missing VM grant hidden from administrator")
	}
	call("PATCH", accessPath, adminToken, scope("vm", vm, true), true, 403)
	call("PATCH", accessPath, adminToken, scope("vm", vm, false), true, 204)
	_, err = db.Exec(ctx, "UPDATE host_resources SET present=true WHERE id=$1", vm)
	must(err)
	readAccess(0)

	for _, item := range []struct {
		kind, id string
		n        int
	}{{"datacenter", dc, 7}, {"cluster", cluster, 6}, {"host", host, 5}, {"vm", vm, 1}} {
		grant := scope(item.kind, item.id, true)
		grant.Role = "infrastructure-operator"
		grant.Power = true
		call("PATCH", accessPath, auditToken, grant, true, 403)
		call("PATCH", accessPath, adminToken, grant, true, 204)
		for _, entry := range readAccess(item.n) {
			if entry.Power != (entry.Kind == "vm") || entry.Delegated != (entry.ID == item.id && entry.Kind == item.kind) {
				t.Fatal("incorrect effective VM control", entry)
			}
		}
		call("GET", "/api/v1/inventory", scopedCookie, nil, false, 403)
		*grant.Grant = false
		call("PATCH", accessPath, adminToken, grant, true, 204)
		readAccess(0)
	}
	// All built-in roles are projected at every supported scope. Roles
	// without inventory.read may not be granted through this interface.
	var standard []string
	must(db.QueryRow(ctx, "SELECT ARRAY(SELECT id FROM roles WHERE organization_id IS NULL ORDER BY id)").Scan(&standard))
	for _, role := range standard {
		var visible bool
		must(db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM role_permissions WHERE role_id=$1 AND permission_id='inventory.read')", role).Scan(&visible))
		for _, kind := range []string{"datacenter", "cluster", "host", "vm", "container", "storage", "backup-server"} {
			var resource string
			must(db.QueryRow(ctx, "SELECT id::text FROM inventory_scopes WHERE org=$1 AND kind=$2", org, kind).Scan(&resource))
			grant := scope(kind, resource, true)
			grant.Role = role
			if !visible {
				call("PATCH", accessPath, adminToken, grant, true, 403)
				continue
			}
			call("PATCH", accessPath, adminToken, grant, true, 204)
			count := map[string]int{"datacenter": 7, "cluster": 6, "host": 5}[kind]
			for _, entry := range readAccess(max(1, count)) {
				if entry.Power || entry.Delegated || !slices.Contains(append(entry.Direct, entry.Inherited...), role) {
					t.Fatalf("incorrect role projection %s %s", kind, role)
				}
			}
			*grant.Grant = false
			call("PATCH", accessPath, adminToken, grant, true, 204)
			readAccess(0)
		}
	}
	// Access CLI over TLS against the same directory and grants.
	if addr := os.Getenv("BBHYPER_TEST_RECOVERY_REDIS"); addr != "" {
		cache := redis.NewClient(&redis.Options{Addr: addr})
		defer cache.Close()
		dir := t.TempDir()
		bin, ca := filepath.Join(dir, "access"), filepath.Join(dir, "test.pem")
		if output, err := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", bin, "../cmd/bbhyper-access").CombinedOutput(); err != nil {
			t.Fatalf("build CLI: %v %s", err, output)
		}
		localName, otherName := "cli-"+admin[:8], "cli-"+foreign[:8]
		createCLI := func(name, token string) string {
			var account struct{ ID string }
			must(json.Unmarshal(call(http.MethodPost, directory, token, auth.CreateAccountInput{Username: name, Password: password, RoleID: "auditor"}, true, http.StatusCreated), &account))
			return account.ID
		}
		localID, otherID := createCLI(localName, adminToken), createCLI(otherName, foreignToken)
		api := &Server{auth: authentication, db: db, log: log, secure: true, redis: cache, jobs: jobs.New(db, nil, nil, nil, nil, nil, nil, nil)}
		ts := httptest.NewUnstartedServer(nil)
		api.origin = "https://" + ts.Listener.Addr().String()
		ts.Config.Handler = api.Handler()
		if dist := os.Getenv("BBHYPER_TEST_ACCESS_WEB"); dist != "" {
			mux := http.NewServeMux()
			mux.Handle("/api/", ts.Config.Handler)
			mux.Handle("/", http.FileServer(http.Dir(dist)))
			ts.Config.Handler = mux
		}
		ts.StartTLS()
		defer ts.Close()
		if os.Getenv("BBHYPER_TEST_ACCESS_WEB") != "" {
			data, err := json.Marshal(map[string]string{"origin": ts.URL, "user": scopedCookie, "admin": adminToken, "foreign": foreignToken, "account": scoped, "dc": dc, "other": otherDC})
			must(err)
			cmd := exec.CommandContext(ctx, "node", "../../tests/access-live.cjs")
			cmd.Stdin = bytes.NewReader(data)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("live inventory browser: %v %.260s", err, out)
			}
			clear(data)
			t.Log("verified live desktop and mobile isolation with PostgreSQL and HTTPS")
		}
		must(os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0600))
		checkCLI := func(name, id, organization, role, search string, want int) {
			t.Helper()
			cmd := exec.CommandContext(ctx, bin, "--server", ts.URL, "--user", name, "--search", search, "--inventory")
			cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca)
			cmd.Stdin = bytes.NewBufferString(password + "\n")
			out, err := cmd.CombinedOutput()
			if bytes.Contains(out, []byte(password)) || bytes.Contains(out, []byte("csrfToken")) {
				t.Fatal("sensitive CLI output")
			}
			if want < 0 {
				if err == nil || !bytes.Contains(out, []byte("HTTP 403")) {
					t.Fatal("expected directory denial", err)
				}
			} else {
				if err != nil {
					t.Fatalf("access CLI: %v %.140s", err, out)
				}
				var response struct {
					User      auth.User
					Directory auth.AccountDirectory
					Inventory []auth.InventoryAccess
				}
				must(json.Unmarshal(out, &response))
				var grants []string
				must(db.QueryRow(ctx, "SELECT ARRAY(SELECT permission_id FROM role_permissions WHERE role_id=$1 ORDER BY permission_id)", role).Scan(&grants))
				wantScopes := 0
				if slices.Contains(grants, "inventory.read") {
					wantScopes = 7
					if organization == foreignOrg {
						wantScopes = 1
					}
				}
				if len(response.Inventory) != wantScopes {
					t.Fatalf("CLI %s returned %d scopes, want %d", role, len(response.Inventory), wantScopes)
				}
				if response.User.ID != id || response.User.OrganizationID != organization || !slices.Equal(response.User.Permissions, grants) || response.Directory.Total != want || len(response.Directory.Accounts) != want || want == 1 && response.Directory.Accounts[0].ID != id {
					t.Fatal("incorrect CLI scope", role)
				}
			}
			var active int
			must(db.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE user_id=$1 AND expires_at>now()", id).Scan(&active))
			if active != 0 {
				t.Fatal("CLI left an active session")
			}
		}
		checkCLI(otherName, otherID, foreignOrg, "auditor", localName, 0)
		checkCLI(localName, localID, org, "auditor", otherName, 0)
		checkCLI(localName, localID, org, "auditor", localName, 1)
		var roles []string
		must(db.QueryRow(ctx, "SELECT ARRAY(SELECT id FROM roles WHERE organization_id IS NULL ORDER BY id)").Scan(&roles))
		for i, role := range roles {
			// Use independent accounts so real per-account login limits apply.
			name := localName + "-" + strconv.Itoa(i)
			id := createCLI(name, adminToken)
			_, err := db.Exec(ctx, "UPDATE role_assignments SET role_id=$1 WHERE user_id=$2", role, id)
			must(err)
			checkCLI(name, id, org, role, "", 0)
			if role == "read-only" {
				checkCLI(name, id, org, role, localName, -1)
			}
		}
		// Inspect a real scoped session with no organization role through
		// the CLI as well, both before and after revocation.
		scopedName := localName + "-branch"
		scopedID := createCLI(scopedName, adminToken)
		_, err = db.Exec(ctx, "DELETE FROM role_assignments WHERE user_id=$1", scopedID)
		must(err)
		branch := scope("datacenter", dc, true)
		branch.Role = "infrastructure-operator"
		branch.Power = true
		for _, enable := range []bool{true, false} {
			*branch.Grant = enable
			call("PATCH", directory+"/"+scopedID+"/access", adminToken, branch, true, 204)
			cmd := exec.CommandContext(ctx, bin, "--server", ts.URL, "--user", scopedName, "--inventory")
			cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca)
			cmd.Stdin = bytes.NewBufferString(password + "\n")
			data, err := cmd.Output()
			must(err)
			var response struct {
				User      auth.User
				Inventory []auth.InventoryAccess
			}
			must(json.Unmarshal(data, &response))
			if len(response.User.Permissions) != 0 || enable && len(response.Inventory) != 7 || !enable && len(response.Inventory) != 0 {
				t.Fatal("CLI scoped inventory or global permission mismatch")
			}
			for _, row := range response.Inventory {
				if row.ID == otherDC || row.Power != (row.Kind == "vm") || row.Delegated != (row.Kind == "datacenter") {
					t.Fatal("CLI scope isolation", row)
				}
			}
		}
		if os.Getenv("BBHYPER_TEST_AUTOMATION") == "1" {
			name := localName + "-policy"
			id := createCLI(name, adminToken)
			_, err := db.Exec(ctx, "UPDATE role_assignments SET role_id='super-admin' WHERE user_id=$1", id)
			must(err)
			cmd := exec.CommandContext(ctx, "bash", "../../tests/automation.sh", ts.URL, name, localName, id)
			cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca)
			cmd.Stdin = bytes.NewBufferString(password + "\n")
			out, err := cmd.CombinedOutput()
			if bytes.Contains(out, []byte(password)) || bytes.Contains(out, []byte("csrfToken")) {
				t.Fatal("sensitive automation output")
			}
			if err != nil || !bytes.Contains(out, []byte("BBHYPER_AUTOMATION_OK")) {
				t.Fatalf("automation: %v %s", err, out[max(0, len(out)-1800):])
			}
			var writes int
			must(db.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE actor_id=$1 AND action LIKE 'storage.policy.%' AND result='applied'", id).Scan(&writes))
			if writes != 5 {
				t.Fatalf("expected five audited policy changes, got %d", writes)
			}
			t.Log("verified Terraform, Ansible, CLI and RBAC against live HTTPS API")
		}
		t.Logf("verified HTTPS CLI, sign-out and isolation for %d standard roles", len(roles))
	}

}
