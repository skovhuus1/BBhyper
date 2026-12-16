package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestLocalDatastoreDedicatedDeadline(t *testing.T) {
	agentID, id := compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	change := storage.LocalDatastoreChange{Name: "Test", Disk: storage.ZFSPoolDiskRef{ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)}}
	handler, err := Handler(token, agentID, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ChangeLocalDatastore: func(ctx context.Context, key string, request storage.LocalDatastoreChange) (LocalDatastoreResult, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < 10*time.Minute || request != change || key != id {
				t.Error("wrong deadline or request")
			}
			time.Sleep(60 * time.Millisecond)
			return LocalDatastoreResult{Name: request.Name, Filesystem: &storage.LocalDatastoreFilesystem{UUID: key}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.client.Timeout = time.Millisecond
	result, err := client.ChangeLocalDatastore(t.Context(), agentID, id, change)
	if err != nil || !result.Matches(id, change) || client.client.Timeout != time.Millisecond {
		t.Fatal(result, err)
	}
}
