package inventory

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestExternalISOVisibilityDatabase(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_ISO_DB")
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
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	var owner auth.User
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('external ISO lab') RETURNING id::text").Scan(&owner.OrganizationID))
	must(db.QueryRow(ctx, `INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text`,
		owner.OrganizationID, compute.NewID()+"@example.test").Scan(&owner.ID))
	key := []byte(strings.Repeat("x", 32))
	vault, err := secrets.New(key)
	must(err)
	service := New(db, vault, nil, time.Minute)
	token := base64.RawURLEncoding.EncodeToString(key)
	agentID := compute.NewID()
	ref := compute.ExternalISO{Store: "images", Path: "image.iso", Revision: strings.Repeat("1", 64)}
	replacement := ref
	replacement.Revision = strings.Repeat("2", 64)
	entry := compute.ISOEntry{Name: ref.Path, Path: ref.Path, Bytes: 17 * 2048, Modified: time.Now().Format(time.RFC3339), ISO: ref}
	handler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
		return agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "iso-fixture", Version: "ci", Kernel: "6.12",
			Capabilities: agent.Capabilities{ISOLibrary: true, ISOShared: true},
			Resources:    []agent.Resource{{Kind: "host", ExternalID: agentID, Name: "ISO fixture", Node: "iso-fixture", Status: "online"}}}, nil
	}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
		BrowseISO: func(_ context.Context, _ string, r compute.ISOLibraryRequest) (compute.ISOLibraryResult, error) {
			switch {
			case r.Reference == ref || r.FilePath == "/srv/images/image.iso":
				return compute.ISOLibraryResult{File: &entry}, nil
			case r.Store == ref.Store:
				return compute.ISOLibraryResult{Entries: []compute.ISOEntry{entry}}, nil
			default:
				return compute.ISOLibraryResult{}, agent.VMError{Code: "vm_iso_changed"}
			}
		},
	})
	must(err)
	node := httptest.NewTLSServer(handler)
	defer node.Close()
	host, err := service.Register(ctx, owner, RegisterInput{Name: "Host", Datacenter: "Lab", Endpoint: node.URL, Token: token,
		TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
	must(err)
	if _, err := service.SetExternalISOHidden(ctx, owner, host, []compute.ExternalISO{ref, replacement}, true); !errors.Is(err, agent.VMError{Code: "vm_iso_changed"}) {
		t.Fatalf("batch with stale revision: %v", err)
	}
	must(jobs.CheckExternalISOVisible(ctx, db, owner.OrganizationID, host, ref))
	changed, err := service.SetExternalISOHidden(ctx, owner, host, []compute.ExternalISO{ref}, true)
	must(err)
	if changed != 1 {
		t.Fatalf("hide changed %d rows", changed)
	}
	changed, err = service.SetExternalISOHidden(ctx, owner, host, []compute.ExternalISO{ref}, true)
	must(err)
	if changed != 0 {
		t.Fatalf("repeat hide changed %d rows", changed)
	}
	// A fresh management instance observes persisted visibility independently of the agent.
	service = New(db, vault, nil, time.Minute)
	if _, err := service.BrowseISO(ctx, owner.OrganizationID, host, compute.ISOLibraryRequest{FilePath: "/srv/images/image.iso"}); !errors.Is(err, agent.VMError{Code: "iso_library_hidden"}) {
		t.Fatalf("hidden direct path: %v", err)
	}
	listed, err := service.BrowseISO(ctx, owner.OrganizationID, host, compute.ISOLibraryRequest{Store: ref.Store})
	must(err)
	if len(listed.Entries) != 0 {
		t.Fatalf("hidden entry in directory: %+v", listed.Entries)
	}
	must(jobs.CheckExternalISOVisible(ctx, db, owner.OrganizationID, host, replacement))
	page, err := service.ListHiddenISOs(ctx, owner.OrganizationID, host, "")
	must(err)
	if len(page.Files) != 1 || page.Files[0].File != ref {
		t.Fatalf("hidden catalog: %+v", page)
	}
	if _, err := service.ListHiddenISOs(ctx, compute.NewID(), host, ""); !errors.Is(err, agent.VMError{Code: "host_not_found"}) {
		t.Fatalf("catalog outside organization: %v", err)
	}
	node.Close()
	changed, err = service.SetExternalISOHidden(ctx, owner, host, []compute.ExternalISO{ref}, false)
	must(err)
	if changed != 1 {
		t.Fatalf("offline restore changed %d rows", changed)
	}
	must(jobs.CheckExternalISOVisible(ctx, db, owner.OrganizationID, host, ref))
}
