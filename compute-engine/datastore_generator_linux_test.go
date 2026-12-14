package compute

import (
	"testing"

	"virtualization-platform/host-os"
)

func TestLegacyDatastoreGenerator(t *testing.T) {
	script, err := hostos.VMTransfer.ReadFile("rootfs" + localDatastoreGenerator)
	if err != nil {
		t.Fatal(err)
	}
	if !legacyDatastoreGenerator(0644, script) {
		t.Fatal("the non-executable ISO generator must be repaired")
	}
	if legacyDatastoreGenerator(0755, script) || legacyDatastoreGenerator(0600, script) ||
		legacyDatastoreGenerator(0644, []byte("# local override\n")) {
		t.Fatal("do not replace an executable generator or an administrator override")
	}
}
