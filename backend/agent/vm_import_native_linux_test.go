package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
)

func TestNativeVMImportJob(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_IMPORT_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian node with the BBHyper VM import unit installed")
	}
	if !compute.VMImportReady() {
		t.Fatal("VM import unit, import directory and disk tools are required")
	}
	provider := Linux{AgentID: compute.NewID()}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	handler, err := Handler(token, provider.AgentID, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		PreviewDiskImport: provider.PreviewDiskImport,
		ImportVM:          provider.ImportVM,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	client, err := NewClient(server.URL, token, string(certificate), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for _, changed := range []bool{false, true} {
		id := compute.NewID()
		source := id + " test disk.raw"
		path := filepath.Join(compute.DiskImportInbox, source)
		content := make([]byte, 12<<20)
		copy(content[512:], "BBHyper durable import")
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		preview, err := client.PreviewDiskImport(ctx, provider.AgentID, DiskImportQuery{Name: source})
		if err != nil || preview.VirtualBytes != uint64(len(content)) {
			t.Fatalf("disk preview: %+v, %v", preview, err)
		}
		if changed {
			content[0] = 1
			if err := os.WriteFile(path, content, 0600); err != nil {
				t.Fatal(err)
			}
		}
		spec := compute.VMImportSpec{Name: "Disposable import", VCPUs: 1, MemoryMiB: 384, DiskBus: compute.DiskBusSATA, Source: preview}
		result, err := client.ImportVM(ctx, provider.AgentID, id, spec)
		if err != nil || result.State != "pending" {
			t.Fatalf("initial dispatch: %+v, %v", result, err)
		}
		for result.State == "pending" && ctx.Err() == nil {
			time.Sleep(500 * time.Millisecond)
			result, err = client.ImportVM(ctx, provider.AgentID, id, spec)
			if err != nil {
				t.Fatal(err)
			}
		}
		if changed {
			if result.State != "failed" || result.ErrorCode != "vm_import_changed" {
				t.Fatalf("changed source: %+v", result)
			}
			if _, err := os.Stat(filepath.Join(compute.DefinitionsDir, id+".json")); !os.IsNotExist(err) {
				t.Fatalf("changed source published a VM: %v", err)
			}
			continue
		}
		if result.State != "completed" || result.VMID != id {
			t.Fatalf("completed import: %+v", result)
		}
		guest, err := compute.Load(compute.DefinitionsDir, id)
		if err != nil || guest.SystemDiskBytes() != preview.VirtualBytes || guest.DiskBus != compute.DiskBusSATA {
			t.Fatalf("imported VM: %+v, %v", guest, err)
		}
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, content) {
			t.Fatalf("source changed: %v", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		repeated, err := client.ImportVM(ctx, provider.AgentID, id, spec)
		if err != nil || repeated != result {
			t.Fatalf("durable result replay: %+v, %v", repeated, err)
		}
	}
}
