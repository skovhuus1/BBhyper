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

func TestOVFDataDiskLayout(t *testing.T) {
	vm := Definition{Version: Version, ID: NewID(), Name: "Slots", VCPUs: 1, MemoryMiB: 512}
	doc, err := encodeExportOVF(vm, 512, 1<<30, nil, ovaExtraDisk{"data-3", 512, 2 << 30, 3, 67})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := parseOVF(doc)
	if err != nil || len(plan.Data) != 1 || plan.Data[0].Slot != 3 || plan.Data[0].Capacity != 2<<30 {
		t.Fatal(plan, err)
	}
	for _, pair := range [][2]string{{"AddressOnParent>3", "AddressOnParent>0"}, {"ovf:/disk/data-3", "ovf:/disk/system"}, {"2147483648", "2147483136"}, {`ovf:fileRef="data-3-file"`, `ovf:fileRef="system-file"`}} {
		if _, err := parseOVF(bytes.Replace(doc, []byte(pair[0]), []byte(pair[1]), 1)); err == nil {
			t.Fatal(pair)
		}
	}
}
