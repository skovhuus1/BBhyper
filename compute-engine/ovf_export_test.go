package compute

import (
	"bytes"
	"testing"
)

func TestOVFExportModernCPU(t *testing.T) {
	vm := Definition{Version: Version, ID: "b5a4cecd-d6da-409e-8687-e4f7bd4c8c0f",
		Name: "Windows Server", VCPUs: 2, MemoryMiB: 4096, DiskBus: DiskBusSATA, ModernCPU: true}
	descriptor, err := encodeExportOVF(vm, 4096, 4<<30, nil)
	if err != nil {
		t.Fatal(err)
	}
	setting := []byte(` modernCPU="true"`)
	if !bytes.Contains(descriptor, setting) {
		t.Fatal("enabled CPU profile was omitted from the OVF")
	}
	for _, tc := range []struct {
		name      string
		value     []byte
		enabled   bool
		wantError bool
	}{
		{name: "Windows profile", value: setting, enabled: true},
		{name: "Legacy archive"},
		{name: "Explicit false", value: []byte(` modernCPU="false"`)},
		{name: "Invalid flag", value: []byte(` modernCPU="host"`), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := parseOVF(bytes.Replace(descriptor, setting, tc.value, 1))
			if tc.wantError {
				if err == nil {
					t.Fatal("invalid CPU setting was accepted")
				}
				return
			}
			if err != nil || plan.Suggested.ModernCPU != tc.enabled || plan.Suggested.DiskBus != vm.DiskBus {
				t.Fatalf("unexpected import preview: %+v, %v", plan.Suggested, err)
			}
		})
	}
}
