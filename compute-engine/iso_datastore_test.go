package compute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/storage-engine"
)

func TestManagedISOUsesSelectedDatastore(t *testing.T) {
	const name = "installation.iso"
	const datastore = "4db75226-ae8a-46c2-80f3-6ddac3b87c8d"
	library := t.TempDir()
	if err := os.WriteFile(filepath.Join(library, name), []byte("legacy ISO"), 0600); err != nil {
		t.Fatal(err)
	}
	vm := Definition{ISO: name}
	if path, err := vm.ISOFile(library); err != nil || path != filepath.Join(library, name) {
		t.Fatalf("legacy ISO path = %q, err = %v", path, err)
	}

	vm.ISOStorageID = datastore
	path, err := vm.AttachedISO().path(library)
	if err != nil || path != filepath.Join(storage.ManagedISOStorePath(datastore), name) {
		t.Fatalf("selected ISO path = %q, err = %v", path, err)
	}
	if path, err := vm.ISOFile(library); err == nil || path != "" {
		t.Fatalf("missing selected datastore used legacy library: path = %q, err = %v", path, err)
	}

	vm.ISOTemporary, vm.ISOSHA256 = true, strings.Repeat("a", 64)
	path, err = vm.AttachedISO().path(library)
	if err != nil || path != filepath.Join(storage.ManagedISOStorePath(datastore), MediaCacheName, vm.ISOSHA256+".iso") {
		t.Fatalf("selected temporary ISO path = %q, err = %v", path, err)
	}
}
