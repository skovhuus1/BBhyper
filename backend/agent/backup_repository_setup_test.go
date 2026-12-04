package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestS3ConnectionRequiresControllerIdentity(t *testing.T) {
	const host = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	request := backup.S3ConnectionRequest{RepositoryID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0",
		Endpoint: "https://minio.example", Bucket: "backups", Region: "us-east-1",
		S3Credentials: backup.S3Credentials{AccessKey: "fixture-access", SecretKey: "fixture-secret"}}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		TestS3Connection: func(_ context.Context, id string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
			if id != host || input != request {
				return backup.S3RepositoryCheck{}, VMError{"invalid_backup_s3_connection"}
			}
			return backup.S3RepositoryCheck{Ready: true, ProbeCleaned: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewRequest(http.MethodPut, "/v1/backup-repository-s3-test/"+host, bytes.NewReader(body))
	plain.Header.Set("Authorization", "Bearer "+token)
	plain.Header.Set("X-BBHyper-Agent-ID", host)
	plain.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, plain)
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), request.SecretKey) {
		t.Fatalf("an unverified controller could use the secure S3 connection endpoint: %d", response.Code)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result, err := client.TestS3Connection(t.Context(), host, request)
	if err != nil || !result.Ready || !result.ProbeCleaned {
		t.Fatalf("a verified controller could not test the S3 connection: %+v, %v", result, err)
	}
}
