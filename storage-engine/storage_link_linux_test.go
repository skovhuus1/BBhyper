package storage

import (
	"os"
	"testing"
)

func TestStorageLinkIdentity(t *testing.T) {
	for path, want := range map[string]string{
		"/sys/devices/platform/host6/session2/target6:0:0/6:0:0:1/block/sda": "iscsi",
		"/sys/devices/pci/host2/rport-2:0-7/target2:0:1/2:0:1:0/block/sdb":   "fc",
		"/sys/devices/pci/host2/target2:0:1/2:0:1:0/block/sdb":               "",
		"/sys/devices/pci/host2/session-forged/block/sda":                    "",
	} {
		if scsiProtocol(path) != want {
			t.Fatalf("incorrect SCSI transport %s", path)
		}
	}
	dir := t.TempDir()
	for _, proto := range []string{"iscsi", "fc", "rbd", "smb", "nfs"} {
		r, _, err := probeLink(linkConfig{Name: "lab", Path: dir, Protocol: proto}, true)
		if err == nil || r.State != "unavailable" {
			t.Fatal("accepted uncovered mount point")
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal("probe touched fallback storage")
	}
}

func TestCephHealthIdentity(t *testing.T) {
	data := []byte(`{"fsid":"store","health":{"status":"HEALTH_WARN"}}`)
	if cephStatus("store", data) != "warning" || cephStatus("other", data) != "unknown" || cephStatus("store", nil) != "unknown" {
		t.Fatal("unverified cluster status")
	}
}
