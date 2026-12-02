package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestBackupCatalogRequiresControllerIdentity(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const repo = "2d8e6751-2403-405a-9b72-54b3a5abf7b0"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		BackupCatalog: func(_ context.Context, _ string, query backup.CatalogQuery) (backup.Catalog, error) {
			if query.RepositoryID == "" {
				return backup.Catalog{Repositories: []backup.RepositorySummary{{ID: repo, Name: "Local"}}}, nil
			}
			return backup.Catalog{RepositoryID: "different"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := func(agentID, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPut, "/v1/backup-catalog/"+id, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-BBHyper-Agent-ID", agentID)
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request(id, "{}"))
	if response.Code != http.StatusForbidden {
		t.Fatalf("the agent served backup metadata without verified TLS: %d", response.Code)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	catalog, err := client.BackupCatalog(t.Context(), id, backup.CatalogQuery{})
	if err != nil || len(catalog.Repositories) != 1 || catalog.Repositories[0].ID != repo {
		t.Fatalf("verified controller did not receive repository metadata: %+v, %v", catalog, err)
	}
	if _, err := client.BackupCatalog(t.Context(), repo, backup.CatalogQuery{}); !errors.Is(err, VMError{"host_identity"}) {
		t.Fatalf("a different agent ID was accepted: %v", err)
	}
	if _, err := client.BackupCatalog(t.Context(), id, backup.CatalogQuery{RepositoryID: repo, Limit: 25}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a response for another repository was accepted: %v", err)
	}
}
