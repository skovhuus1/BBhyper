//go:build linux

package compute

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveLibraryISOProtectsReferencesAndReplacements(t *testing.T) {
	dir := t.TempDir()
	store := ISOStore{ID: "library", Directory: dir}
	path := filepath.Join(dir, "image.iso")
	data := make([]byte, 17*2048)
	copy(data[16*2048+1:], "CD001")
	write := func(content []byte) {
		t.Helper()
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() ExternalISO {
		t.Helper()
		result, err := resolveISOEntry(store, "image.iso", "")
		if err != nil {
			t.Fatal(err)
		}
		return result.File.ISO
	}
	write(data)
	old := read()
	inUse := errors.New("referenced fixture")
	if removed, err := removeLibraryISO(t.Context(), store, old, func(os.FileInfo) error { return inUse }); removed || !errors.Is(err, inUse) {
		t.Fatalf("referenced ISO: removed=%t, err=%v", removed, err)
	}
	allow := func(os.FileInfo) error { return nil }
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	data[0] = 1
	write(data)
	if removed, err := removeLibraryISO(t.Context(), store, old, allow); removed || !errors.Is(err, ErrISORevision) {
		t.Fatalf("stale revision: removed=%t, err=%v", removed, err)
	}
	current := read()
	referent := filepath.Join(dir, "external.iso")
	if err := os.Rename(path, referent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(referent, path); err != nil {
		t.Fatal(err)
	}
	if removed, err := removeLibraryISO(t.Context(), store, current, allow); removed || !errors.Is(err, ErrISORevision) {
		t.Fatalf("symlink replacement: removed=%t, err=%v", removed, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(referent, path); err != nil {
		t.Fatal(err)
	}
	current = read()
	if removed, err := removeLibraryISO(t.Context(), store, current, allow); !removed || err != nil {
		t.Fatalf("confirmed revision: removed=%t, err=%v", removed, err)
	}
	if removed, err := removeLibraryISO(t.Context(), store, current, allow); removed || err != nil {
		t.Fatalf("replayed removal: removed=%t, err=%v", removed, err)
	}
	contents, err := os.ReadFile(referent)
	if err != nil || !bytes.Equal(contents, data) {
		t.Fatalf("external hard link changed: %v", err)
	}
}
