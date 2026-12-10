package storage

import "testing"

func TestZFSBlockDeviceEligibilityProtectsExistingStorage(t *testing.T) {
	writable, yes := false, true
	block := zfsBlockDevice{Type: "disk", Transport: "sas", Size: 128 << 30, Serial: "Fixture identity",
		MajorMinor: "8:32", ReadOnly: &writable, Removable: &writable}
	link := "/dev/disk/by-id/wwn-fixture"
	if reason := block.createDisposition(link); reason != "" {
		t.Fatalf("eligible disk rejected as %s", reason)
	}
	cases := []struct {
		want   string
		change func(*zfsBlockDevice)
	}{
		{"readonly", func(d *zfsBlockDevice) { d.ReadOnly = &yes }},
		{"removable", func(d *zfsBlockDevice) { d.Removable = &yes }},
		{"unavailable", func(d *zfsBlockDevice) { d.MajorMinor = "" }},
		{"in_use", func(d *zfsBlockDevice) { d.Mountpoints = []string{"/"} }},
		{"in_use", func(d *zfsBlockDevice) { d.Mountpoints = []string{"[SWAP]"} }},
		{"in_use", func(d *zfsBlockDevice) { d.Children = []zfsBlockDevice{{}} }},
		{"nonlocal", func(d *zfsBlockDevice) { d.Transport = "iscsi" }},
		{"too_small", func(d *zfsBlockDevice) { d.Size = 50 << 20 }},
		{"unstable", func(d *zfsBlockDevice) { d.Serial = "" }},
	}
	for _, check := range cases {
		device := block
		check.change(&device)
		if reason := device.createDisposition(link); reason != check.want {
			t.Fatalf("candidate returned %q, want %q", reason, check.want)
		}
	}
}
