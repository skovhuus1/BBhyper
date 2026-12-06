package compute

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/host-os"
)

func TestInstallManagementGatewayRuntime(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to exercise the runtime ownership checks")
	}
	root := t.TempDir()
	for _, directory := range []string{"usr/lib/bbhyper", "etc/systemd/system"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0755); err != nil {
			t.Fatal(err)
		}
	}
	helper := filepath.Join(root, managementGatewayHelper)
	changedUnit := filepath.Join(root, "etc/systemd/system", managementGatewayUnits[0])
	if err := os.WriteFile(helper, []byte("previous signed gateway helper"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changedUnit, []byte("local unit"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := installManagementGatewayRuntime(root); err == nil || !strings.Contains(err.Error(), "has local changes") {
		t.Fatalf("local unit was not reported: %v", err)
	}
	for path, want := range map[string]string{helper: "previous signed gateway helper", changedUnit: "local unit"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s changed before validation: %q, %v", path, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "etc/systemd/system", managementGatewayUnits[1])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runtime was partially installed despite the conflicting unit: %v", err)
	}
	if err := os.Remove(changedUnit); err != nil {
		t.Fatal(err)
	}
	if err := installManagementGatewayRuntime(root); err != nil {
		t.Fatal(err)
	}
	if err := installManagementGatewayRuntime(root); err != nil {
		t.Fatalf("second startup failed: %v", err)
	}
	paths := map[string]os.FileMode{managementGatewayHelper: 0755}
	for _, unit := range managementGatewayUnits {
		paths["etc/systemd/system/"+unit] = 0644
	}
	for path, mode := range paths {
		want, err := hostos.ManagementGateway.ReadFile("rootfs/" + path)
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, path)
		data, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("%s does not match the signed runtime: %v", path, err)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != mode {
			t.Fatalf("%s has mode %v, want %v", path, info.Mode(), mode)
		}
	}
}
