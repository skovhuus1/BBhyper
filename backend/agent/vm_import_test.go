package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestVMImportUsesSelectedCPUProfile(t *testing.T) {
	agentID := compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	var received compute.VMImportSpec
	handler, err := Handler(token, agentID, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ImportVM: func(_ context.Context, _ string, spec compute.VMImportSpec) (compute.VMImportStatus, error) {
			received = spec
			return compute.VMImportStatus{State: "pending"}, nil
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
	spec := compute.VMImportSpec{
		Name: "Windows Server", VCPUs: 2, MemoryMiB: 4096, DiskBus: compute.DiskBusSATA,
		Source: compute.DiskImportSource{Name: "windows.ova", Revision: strings.Repeat("a", 64),
			VirtualBytes: 64 << 30, Suggested: compute.DiskImportSuggestion{ModernCPU: true}},
	}
	for _, selected := range []bool{false, true} {
		spec.ModernCPU = selected
		if _, err := client.ImportVM(t.Context(), agentID, compute.NewID(), spec); err != nil {
			t.Fatal(err)
		}
		if received.ModernCPU != selected || received.Source.Suggested.ModernCPU ||
			received.Source.Revision != spec.Source.Revision {
			t.Fatalf("unexpected import request for selected CPU profile %t: %+v", selected, received)
		}
	}
}
