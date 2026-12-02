package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
)

func TestNativeVMExportJob(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_EXPORT_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian node with the BBHyper VM export unit installed")
	}
	if !compute.VMExportReady() {
		t.Fatal("VM export unit and disk tools are required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	inputDisk := filepath.Join(t.TempDir(), "first.raw")
	data := make([]byte, 12<<20)
	copy(data[512:], "verified web export source")
	if err := os.WriteFile(inputDisk, data, 0600); err != nil {
		t.Fatal(err)
	}
	vm, err := compute.ImportLocalVM(ctx, compute.Definition{Version: compute.Version, ID: compute.NewID(),
		Name: "Web export source", VCPUs: 1, MemoryMiB: 384, DiskBus: compute.DiskBusVirtIO}, inputDisk, "raw")
	if err != nil {
		t.Fatal(err)
	}
	provider := Linux{AgentID: compute.NewID()}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{41}, 32))
	handler, err := Handler(token, provider.AgentID, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ExportVM: provider.ExportVM, OpenVMExport: compute.OpenVMExport,
	})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, identity := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	spec := compute.VMExportSpec{VMID: vm.ID, Revision: vm.Revision()}
	wait := func(id string, input compute.VMExportSpec) compute.VMExportStatus {
		t.Helper()
		tick := time.NewTicker(400 * time.Millisecond)
		defer tick.Stop()
		for {
			got, err := client.ExportVM(ctx, provider.AgentID, id, input)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != "pending" {
				return got
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-tick.C:
			}
		}
	}
	id := compute.NewID()
	status := wait(id, spec)
	if status.State != "completed" || !status.Artifact.Valid() {
		t.Fatalf("native export failed: %+v", status)
	}
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/export.ova", nil)
	read := func(req *http.Request, code int) []byte {
		t.Helper()
		res, err := client.VMExportDownload(req, provider.AgentID, id, status.Artifact)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != code {
			t.Fatalf("download status: %d != %d", res.StatusCode, code)
		}
		got, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	body := read(request, http.StatusOK)
	if int64(len(body)) != status.Artifact.Bytes || fmt.Sprintf("%x", sha256.Sum256(body)) != status.Artifact.SHA256 {
		t.Fatal("download does not match the saved receipt")
	}
	request.Header.Set("Range", "bytes=128-255")
	request.Header.Set("If-Range", exportETag(status.Artifact))
	if partial := read(request, http.StatusPartialContent); !bytes.Equal(partial, body[128:256]) {
		t.Fatal("the range request returned unexpected bytes")
	}
	if err := os.Remove(filepath.Join(compute.DefinitionsDir, ".export-jobs", id, "result.json")); err != nil {
		t.Fatal(err)
	}
	if recovered := wait(id, spec); recovered != status {
		t.Fatalf("a lost receipt changed the existing export: %+v", recovered)
	}
	bad := spec
	bad.Revision = strings.Repeat("a", 64)
	var failure VMError
	if _, err := client.ExportVM(ctx, provider.AgentID, id, bad); !errors.As(err, &failure) || failure.Code != "vm_export_conflict" {
		t.Fatalf("an existing export accepted another request: %v", err)
	}
	if stale := wait(compute.NewID(), bad); stale.State != "failed" || stale.ErrorCode != "vm_revision_changed" {
		t.Fatalf("a stale source revision was accepted: %+v", stale)
	}
}
