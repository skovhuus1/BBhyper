package compute

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGuestFirmwareKeepsExistingBIOSDefinition(t *testing.T) {
	bios := Definition{Version: Version, ID: NewID(), Name: "legacy", VCPUs: 1, MemoryMiB: 512, DiskGiB: 2}
	previous, err := json.Marshal(bios)
	if err != nil {
		t.Fatal(err)
	}
	bios.GuestFirmware.Mode = FirmwareBIOS
	explicit, err := json.Marshal(bios)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(previous, explicit) || bytes.Contains(explicit, []byte("guestFirmware")) {
		t.Fatalf("the BIOS default changed the persisted definition: %s", explicit)
	}
	bios.GuestFirmware.SecureBoot = true
	if err := bios.Validate(); err == nil {
		t.Fatal("Secure Boot requires UEFI")
	}
	bios.GuestFirmware = GuestFirmware{Mode: FirmwareUEFI, SecureBoot: true, TPM2: true}
	if err := bios.Validate(); err != nil {
		t.Fatal(err)
	}
	bios.UbuntuAutoinstall = true
	if err := bios.Validate(); err == nil {
		t.Fatal("Ubuntu's direct-kernel installer must not bypass the selected firmware")
	}
}

func TestGuestEFIVariablesAreNeverReplaced(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux firmware file permissions")
	}
	state := t.TempDir()
	template := filepath.Join(t.TempDir(), "vars.fd")
	if err := os.WriteFile(template, []byte("template"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := prepareEFIVariables(root, template, false); err == nil {
		t.Fatal("existing disk must not get a replacement EFI store")
	}
	if err := prepareEFIVariables(root, template, true); err != nil {
		t.Fatal(err)
	}
	updated := []byte("new vars")
	if err := root.WriteFile(efiState, updated, 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareEFIVariables(root, template, false); err != nil {
		t.Fatal(err)
	}
	data, err := root.ReadFile(efiState)
	if err != nil || !bytes.Equal(data, updated) {
		t.Fatalf("EFI store content changed: %q, %v", data, err)
	}
}
