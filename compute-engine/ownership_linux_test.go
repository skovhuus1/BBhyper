//go:build linux

package compute

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

func TestClusterLaunchRequiresAProtectedPermitForThisInvocation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to create a disposable unit runtime directory")
	}
	d := clusteredVMFixture()
	runtimeDir := "/run/bbhyper-guest-" + d.ID
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(runtimeDir, ownershipPermit))
		_ = os.Remove(filepath.Join(runtimeDir, "previous.permit"))
		if err := os.Remove(runtimeDir); err != nil {
			t.Errorf("remove runtime fixture: %v", err)
		}
	})
	t.Setenv("STATE_DIRECTORY", "/var/lib/bbhyper-guest-"+d.ID)
	t.Setenv("RUNTIME_DIRECTORY", runtimeDir)
	t.Setenv("INVOCATION_ID", strings.Repeat("a", 32))
	if err := Run(t.Context(), d); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("QEMU launch with no permit returned %v", err)
	}
	permit, err := vmOwnershipPermit(d, runtimeDir)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(runtimeDir, ownershipPermit)
	if err := os.WriteFile(filename, permit[:], 0444); err != nil {
		t.Fatal(err)
	}
	if err := checkVMOwnershipPermit(d, runtimeDir); err != nil {
		t.Fatal(err)
	}
	modified := d
	modified.Ownership.Generation++
	if err := checkVMOwnershipPermit(modified, runtimeDir); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("permit accepted with a different ownership generation: %v", err)
	}
	t.Setenv("INVOCATION_ID", strings.Repeat("b", 32))
	if err := checkVMOwnershipPermit(d, runtimeDir); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("permit accepted from a previous service invocation: %v", err)
	}
	t.Setenv("INVOCATION_ID", strings.Repeat("a", 32))
	if err := os.Chmod(filename, 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkVMOwnershipPermit(d, runtimeDir); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("writable permit was accepted: %v", err)
	}
	previous := filepath.Join(runtimeDir, "previous.permit")
	if err := os.Chmod(filename, 0444); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filename, previous); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(previous, filename); err != nil {
		t.Fatal(err)
	}
	if err := checkVMOwnershipPermit(d, runtimeDir); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("symbolic link was accepted as an ownership permit: %v", err)
	}
}
