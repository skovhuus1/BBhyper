package inventory

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

func TestRelayVMImportChunk(t *testing.T) {
	sourceID, destinationID, id := compute.NewID(), compute.NewID(), compute.NewID()
	const offset = compute.VMImportChunkBytes
	tail := []byte("last bytes of the export")
	data := append(make([]byte, offset), tail...)
	export := compute.VMImportExport{ID: compute.NewID(), HostID: sourceID,
		Artifact: compute.VMExportArtifact{Bytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	start := func(handler http.HandlerFunc) *agent.Client {
		t.Helper()
		server := httptest.NewTLSServer(handler)
		t.Cleanup(server.Close)
		trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
		client, err := agent.NewClient(server.URL, token, trust, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		return client
	}
	var invalidRange atomic.Bool
	source := start(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/vm-exports/"+export.ID || r.Header.Get("X-BBHyper-Agent-ID") != sourceID {
			http.NotFound(w, r)
			return
		}
		if invalidRange.Load() {
			r.Header.Set("Range", fmt.Sprintf("bytes=0-%d", len(tail)-1))
		}
		w.Header().Set("ETag", `"sha256-`+export.Artifact.SHA256+`"`)
		http.ServeContent(w, r, "fixture.ova", time.Time{}, bytes.NewReader(data))
	})
	var received atomic.Int32
	destination := start(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, tail) || r.URL.Path != "/v1/vm-import-archives/"+id ||
			r.Header.Get("Upload-Offset") != fmt.Sprint(offset) || r.Header.Get("X-BBHyper-Agent-ID") != destinationID {
			http.Error(w, "wrong range or destination", http.StatusBadRequest)
			return
		}
		received.Add(1)
		fmt.Fprintf(w, `{"offset":%d}`, export.Artifact.Bytes)
	})
	transfer := func() error {
		return relayVMImportChunk(t.Context(), source, sourceID, destination, destinationID, id, export, offset, int64(len(tail)))
	}
	if err := transfer(); err != nil {
		t.Fatal(err)
	}
	invalidRange.Store(true)
	if err := transfer(); !errors.Is(err, agent.ErrProtocol) || received.Load() != 1 {
		t.Fatalf("misdirected archive range was forwarded: %v", err)
	}
}
