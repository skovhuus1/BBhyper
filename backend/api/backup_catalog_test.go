package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestBackupCatalogOrganizationAccess(t *testing.T) {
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
	var organization, otherOrganization string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Backup catalog') RETURNING id::text").Scan(&organization))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Other backup catalog') RETURNING id::text").Scan(&otherOrganization))
	user := func(org, role string) (auth.User, string) {
		t.Helper()
		account := auth.User{OrganizationID: org, Email: compute.NewID() + "@example.test"}
		must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			org, account.Email).Scan(&account.ID))
		_, err := db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)", account.ID, role, org)
		must(err)
		raw := make([]byte, 32)
		rand.Read(raw)
		digest := sha256.Sum256(raw)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,$3)",
			digest[:], account.ID, time.Now().Add(time.Hour))
		must(err)
		return account, base64.RawURLEncoding.EncodeToString(raw)
	}
	owner, backupSession := user(organization, "backup-admin")
	_, readOnlySession := user(organization, "read-only")
	_, otherSession := user(otherOrganization, "backup-admin")

	key := bytes.Repeat([]byte{27}, 32)
	vault, err := secrets.New(key)
	must(err)
	authentication, err := auth.New(db, "", key)
	must(err)
	agentID, repositoryID := compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(key)
	rawClient, privateKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	rawCertificate, err := x509.CreateCertificate(rand.Reader, certificate, certificate, rawClient, privateKey)
	must(err)
	identity := &tls.Certificate{Certificate: [][]byte{rawCertificate}, PrivateKey: privateKey}
	controller, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rawCertificate}))
	must(err)
	agentHandler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
		return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "backup-fixture", Version: "ci", Kernel: "6.12",
			Resources: []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "Backup fixture", Node: "backup-fixture", Status: "online"}}}, nil
	}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
		BackupCatalog: func(_ context.Context, _ string, query backup.CatalogQuery) (backup.Catalog, error) {
			if query.RepositoryID == "" {
				return backup.Catalog{Repositories: []backup.RepositorySummary{{ID: repositoryID, Name: "Local repository"}}}, nil
			}
			if query.RepositoryID == repositoryID && query.Offset == 25 && query.Limit == 25 {
				return backup.Catalog{RepositoryID: repositoryID, Points: []backup.PointSummary{}}, nil
			}
			return backup.Catalog{}, agent.VMError{Code: "backup_catalog_missing"}
		},
	})
	must(err)
	node := httptest.NewUnstartedServer(agentHandler)
	node.TLS = controller
	node.StartTLS()
	defer node.Close()
	inventoryService := inventory.New(db, vault, identity, time.Minute)
	host, err := inventoryService.Register(ctx, owner, inventory.RegisterInput{Name: "Backup host", Datacenter: "Lab",
		Endpoint: node.URL, Token: token, TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
	must(err)
	s := &Server{auth: authentication, log: log, inventory: inventoryService}
	handler := s.Handler()
	read := func(path, token string, status int) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: token})
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("GET %s returned %d, want %d: %s", path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}
	catalogURL := "/api/v1/hosts/" + host + "/backup-repositories"
	read(catalogURL, "", http.StatusUnauthorized)
	read(catalogURL, readOnlySession, http.StatusForbidden)
	read(catalogURL, otherSession, http.StatusNotFound)
	var hosts []inventory.BackupHost
	must(json.Unmarshal(read("/api/v1/backup-hosts", otherSession, http.StatusOK), &hosts))
	if len(hosts) != 0 {
		t.Fatalf("another organization saw backup hosts: %+v", hosts)
	}
	must(json.Unmarshal(read("/api/v1/backup-hosts", backupSession, http.StatusOK), &hosts))
	if len(hosts) != 1 || hosts[0].ID != host {
		t.Fatalf("backup admin could not find the enrolled host: %+v", hosts)
	}
	var catalog backup.Catalog
	must(json.Unmarshal(read(catalogURL, backupSession, http.StatusOK), &catalog))
	if len(catalog.Repositories) != 1 || catalog.Repositories[0].ID != repositoryID {
		t.Fatalf("backup admin could not read the node catalog: %+v", catalog)
	}
	read(catalogURL+"/"+repositoryID+"/points?offset=25", backupSession, http.StatusOK)
	read(catalogURL+"/"+repositoryID+"/points?offset=-1", backupSession, http.StatusBadRequest)
}
