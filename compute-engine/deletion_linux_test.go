package compute

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectVMStateAcceptsOnlyTheManagedLayout(t *testing.T) {
	root := t.TempDir()
	id := NewID()
	name := "bbhyper-guest-" + id
	private := filepath.Join(root, "private", name)
	for _, path := range []string{private, filepath.Join(root, name) + "-other"} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(private, "disk.qcow2"), []byte("guest disk"), 0600); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(root, name)
	if err := os.Symlink(private, public); err != nil {
		t.Fatal(err)
	}
	if state, err := InspectVMState(root, id); err != nil || !state.Directory || !state.Disk {
		t.Fatalf("expected DynamicUser state and disk, got %+v %v", state, err)
	}
	if err := os.Remove(public); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(public+"-other", public); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectVMState(root, id); !errors.Is(err, ErrVMStateLayout) {
		t.Fatalf("unexpected link was treated as VM state: %v", err)
	}
	if err := os.Remove(public); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(private, "disk.qcow2")
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside.qcow2"), disk); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectVMState(root, id); !errors.Is(err, ErrVMStateLayout) {
		t.Fatalf("linked disk was treated as managed: %v", err)
	}
}
