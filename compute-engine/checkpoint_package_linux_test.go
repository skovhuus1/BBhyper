package compute

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"virtualization-platform/host-os"
)

func TestCheckpointPackageUpgrade(t *testing.T) {
	script, e := os.ReadFile("../packaging/build-update.sh")
	if e != nil {
		t.Fatal(e)
	}
	for _, suffix := range []string{"service", "timer"} {
		path := "/etc/systemd/system/bbhyper-checkpoint@." + suffix
		content, e := hostos.VMTransfer.ReadFile("rootfs" + path)
		if e != nil || !bytes.Contains(content, []byte("[Unit]")) || !slices.Contains(transferRuntimePaths, path) {
			t.Fatalf("missing signed runtime unit %s: %v", path, e)
		}
		if !bytes.Contains(script, []byte(`"$stage`+path+`"`)) {
			t.Fatalf("new unit %s must not be sent as an unknown update entry to older nodes", path)
		}
	}
}
